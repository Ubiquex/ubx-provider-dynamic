package standin

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const pods = `{"info": {"title": "Kubernetes", "version": "1"}, "paths": {
 "/api/v1/pods": {"post": {"requestBody": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/Pod"}}}},
   "responses": {"201": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/Pod"}}}}}}},
 "/api/v1/pods/{name}": {"parameters": [{"name": "name", "in": "path", "required": true, "schema": {"type": "string"}}],
   "get": {"responses": {"200": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/Pod"}}}}}},
   "patch": {"x-kubernetes-action": "patch", "requestBody": {"content": {"application/merge-patch+json": {"schema": {"$ref": "#/components/schemas/Pod"}}}}, "responses": {"200": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/Pod"}}}}}},
   "delete": {"x-kubernetes-action": "delete", "responses": {"200": {}}}}},
 "components": {"schemas": {
  "io.k8s.apimachinery.pkg.apis.meta.v1.ObjectMeta": {"type": "object", "properties": {"name": {"type": "string"}, "resourceVersion": {"type": "string"}, "uid": {"type": "string"}, "generation": {"type": "integer"},
    "managedFields": {"type": "array", "items": {"type": "object", "properties": {"time": {"type": "string", "format": "date-time"}}}}}},
  "Pod": {"type": "object", "properties": {"metadata": {"$ref": "#/components/schemas/io.k8s.apimachinery.pkg.apis.meta.v1.ObjectMeta"}, "spec": {"type": "object", "properties": {"size": {"type": "integer"}}},
    "status": {"type": "object", "properties": {"replicas": {"type": "integer"}}}}}}}}`

// A cluster gives a thing another resourceVersion, other times and another status with
// nobody doing anything. A change that names an old version isn't taken, and neither
// is what only the API server sets.
func TestAClusterMovesByItself(t *testing.T) {
	spec, err := Read([]byte(pods))
	if err != nil {
		t.Fatal(err)
	}
	s := New(spec)
	srv := httptest.NewServer(s)
	defer srv.Close()
	asks := func(method, path, media, body string) (int, map[string]any, string) {
		t.Helper()
		req, _ := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
		if media != "" {
			req.Header.Set("Content-Type", media)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		raw, _ := io.ReadAll(res.Body)
		var out map[string]any
		_ = json.Unmarshal(raw, &out)
		log := s.Log()
		return res.StatusCode, out, log[len(log)-1].Text
	}
	const one, patch = "/api/v1/pods/a", "application/merge-patch+json"
	if code, _, why := asks("POST", "/api/v1/pods", "application/json", `{"metadata": {"name": "a", "resourceVersion": "7"}}`); code != 409 {
		t.Errorf("a create with a version got %d: %s", code, why)
	}
	if code, _, why := asks("POST", "/api/v1/pods", "application/json", `{"metadata": {"name": "a"}, "spec": {"size": 1}}`); code != 201 {
		t.Fatal(code, why)
	}
	_, first, _ := asks("GET", one, "", "")
	_, second, _ := asks("GET", one, "", "")
	for _, path := range []string{"metadata resourceVersion", "metadata managedFields", "status"} {
		var a, b any = first, second
		for _, name := range strings.Fields(path) {
			a, b = a.(map[string]any)[name], b.(map[string]any)[name]
		}
		if a == nil || fmt.Sprint(a) == fmt.Sprint(b) {
			t.Errorf("%s is %v, and then %v", path, a, b)
		}
	}
	if a, b := first["metadata"].(map[string]any)["uid"], second["metadata"].(map[string]any)["uid"]; a != b || a == nil {
		t.Errorf("the uid is %v, and then %v", a, b)
	}

	old, now := first["metadata"].(map[string]any)["resourceVersion"], second["metadata"].(map[string]any)["resourceVersion"]
	if code, _, why := asks("PATCH", one, patch, fmt.Sprintf(`{"metadata": {"resourceVersion": %q}, "spec": {"size": 2}}`, old)); code != 409 || !strings.Contains(why, "has been modified") {
		t.Errorf("a change for an old version got %d: %s", code, why)
	}
	if code, _, why := asks("PATCH", one, patch, fmt.Sprintf(`{"metadata": {"resourceVersion": %q}, "spec": {"size": 2}}`, now)); code != 200 {
		t.Errorf("a change for the version of now got %d: %s", code, why)
	}
	if code, _, why := asks("PATCH", one, patch, `{"metadata": {"uid": "1"}}`); code != 422 {
		t.Errorf("a change of the uid got %d: %s", code, why)
	}
}
