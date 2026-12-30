package standin

import (
	"go/parser"
	"go/token"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

// A stand-in that asked the provider's own code how to read a spec would make
// the mistakes of the provider, and the test would pass.
func TestStandsAlone(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatal(files, err)
	}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, i := range f.Imports {
			if path := strings.Trim(i.Path.Value, `"`); strings.Contains(path, ".") {
				t.Errorf("%s imports %s. The stand-in uses only the standard library", name, path)
			}
		}
	}
}

// small is a spec with one of everything that the stand-in is strict about.
const small = `{
 "info": {"version": "1"},
 "paths": {
  "/zones": {"post": {
    "parameters": [{"name": "api-version", "in": "query", "required": true, "schema": {"type": "string"}}],
    "requestBody": {"required": true, "content": {"application/json": {"schema": {"$ref": "#/components/schemas/new"}}}},
    "responses": {"201": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/answer"}}}}}}},
  "/zones/{zone_id}": {
   "parameters": [{"name": "zone_id", "in": "path", "required": true, "schema": {"type": "string"}}],
   "get": {"responses": {"200": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/answer"}}}}}},
   "patch": {
    "requestBody": {"content": {"application/merge-patch+json": {"schema": {"type": "object", "properties": {"size": {"type": "integer"}}}}}},
    "responses": {"200": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/answer"}}}}}},
   "delete": {"responses": {"204": {}}}},
  "/slow/{name}": {
   "parameters": [{"name": "name", "in": "path", "required": true, "schema": {"type": "string"}}],
   "put": {"requestBody": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/new"}}}},
    "responses": {"202": {}}},
   "get": {"responses": {"200": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/zone"}}}}}},
   "delete": {"responses": {"202": {}}}},
  "/disks/{name}": {
   "parameters": [{"name": "name", "in": "path", "required": true, "schema": {"type": "string"}}],
   "put": {"x-ms-long-running-operation": true,
    "requestBody": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/new"}}}},
    "responses": {"201": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/zone"}}}}}},
   "get": {"responses": {"200": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/zone"}}}}}},
   "delete": {"responses": {"204": {}}}}
 },
 "components": {"schemas": {
  "new": {"type": "object", "required": ["name"], "additionalProperties": false, "properties": {
    "made": {"type": "string", "readOnly": true}, "seen": {"type": "string", "x-ms-mutability": ["read"]},
    "name": {"type": "string"}, "size": {"type": "integer"}, "vmSize": {"type": "string"}, "kind": {"type": "string", "enum": ["a", "b"]}}},
  "zone": {"type": "object", "properties": {
    "id": {"type": "string", "readOnly": true}, "name": {"type": "string"}, "size": {"type": "integer"}, "vmSize": {"type": "string"}, "kind": {"type": "string", "enum": ["a", "b"]}}},
  "answer": {"type": "object", "properties": {"success": {"type": "boolean"}, "result": {"$ref": "#/components/schemas/zone"}}}
 }}}`

func TestStrict(t *testing.T) {
	spec, err := Read([]byte(small))
	if err != nil {
		t.Fatal(err)
	}
	s := New(spec)
	srv := httptest.NewServer(s)
	defer srv.Close()

	const zones, json = "/zones?api-version=1", "application/json"
	for _, c := range []struct {
		does, method, path, media, body string
		status                          int
		reason                          Reason
		answer                          string
	}{
		{"a path that isn't there", "GET", "/zone/1", "", "", 404, Path, ""},
		{"a method that isn't there", "PUT", "/zones/1", json, `{}`, 405, Path, ""},
		{"no query parameter", "POST", "/zones", json, `{"name":"x"}`, 400, Query, ""},
		{"another version", "POST", "/zones?api-version=2", json, `{"name":"x"}`, 400, Query, ""},
		{"a property that only the API sets", "POST", zones, json, `{"name":"x","made":"now"}`, 422, ReadOnly, ""},
		{"one that Azure marks so", "POST", zones, json, `{"name":"x","seen":"now"}`, 422, ReadOnly, ""},
		{"no body", "POST", zones, "", "", 400, NoBody, ""},
		{"another type of body", "POST", zones, "text/plain", `{"name":"x"}`, 415, Media, ""},
		{"no name", "POST", zones, json, `{"size":1}`, 422, Missing, ""},
		{"a property that isn't there", "POST", zones, json, `{"name":"x","colour":"red"}`, 422, Unknown, ""},
		{"a property with another spelling", "POST", zones, json, `{"name":"x","vm_size":"big"}`, 422, Names, ""},
		{"null", "POST", zones, json, `{"name":"x","size":null}`, 422, Null, ""},
		{"a string for a number", "POST", zones, json, `{"name":"x","size":"1"}`, 422, Value, ""},
		{"a value that isn't in the enum", "POST", zones, json, `{"name":"x","kind":"c"}`, 422, Value, ""},
		{"nothing was made yet", "GET", "/zones/1001", "", "", 404, Gone, ""},

		{"a create", "POST", zones, json, `{"name":"x","size":3}`, 201, "", `{"result":{"id":"1001","kind":"a","name":"x","size":3,"vmSize":"example"},"success":true}`},
		{"a read by the name", "GET", "/zones/x", "", "", 404, ID, ""},
		{"a read by the ID", "GET", "/zones/1001", "", "", 200, "", `"name":"x","size":3`},
		{"a change with the type of the create", "PATCH", "/zones/1001", json, `{"size":4}`, 415, Media, ""},
		{"a change", "PATCH", "/zones/1001", "application/merge-patch+json", `{"size":4}`, 200, "", `"name":"x","size":4`},
		{"a read of the change", "GET", "/zones/1001", "", "", 200, "", `"name":"x","size":4`},
		{"a delete of another", "DELETE", "/zones/1002", "", "", 404, Gone, ""},
		{"a delete", "DELETE", "/zones/1001", "", "", 204, "", ""},
		{"a read of what is gone", "GET", "/zones/1001", "", "", 404, Gone, ""},

		{"a create that goes on", "PUT", "/slow/d", json, `{"name":"d"}`, 202, "", ""},
		{"a read that is too early", "GET", "/slow/d", "", "", 404, Waiting, ""},
		{"a read that isn't", "GET", "/slow/d", "", "", 200, "", `"name":"d"`},
		{"a delete that goes on", "DELETE", "/slow/d", "", "", 202, "", ""},
		{"a read that still finds it", "GET", "/slow/d", "", "", 200, Waiting, `"name":"d"`},
		{"a read that doesn't", "GET", "/slow/d", "", "", 404, Gone, ""},

		{"a create of Azure", "PUT", "/disks/d", json, `{"name":"d"}`, 201, "", ""},
		{"a read that is too early", "GET", "/disks/d", "", "", 404, Waiting, ""},
		{"a second read, which doesn't help", "GET", "/disks/d", "", "", 404, Waiting, ""},
		{"a write that is too early", "PUT", "/disks/d", json, `{"name":"d","size":2}`, 409, Waiting, ""},
		{"the first question", "GET", "/standin/operations/0?api-version=1", "", "", 202, "", ""},
		{"a read between the questions", "GET", "/disks/d", "", "", 404, Waiting, ""},
		{"the second question", "GET", "/standin/operations/0?api-version=1", "", "", 204, "", ""},
		{"a read after the end", "GET", "/disks/d", "", "", 200, "", `"name":"d"`},
		{"a question about nothing", "GET", "/standin/operations/7?api-version=1", "", "", 404, Path, ""},
	} {
		req, _ := http.NewRequest(c.method, srv.URL+c.path, strings.NewReader(c.body))
		if c.media != "" {
			req.Header.Set("Content-Type", c.media)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(res.Body)
		res.Body.Close()
		log := s.Log()
		last := log[len(log)-1]
		if res.StatusCode != c.status || last.Reason != c.reason || !strings.Contains(string(raw), c.answer) {
			t.Errorf("%s: got %d, %q and %s, want %d, %q and %s", c.does, res.StatusCode, last.Reason, raw, c.status, c.reason, c.answer)
		}
		if c.reason != "" && last.Text == "" {
			t.Errorf("%s: refused without saying why", c.does)
		}
	}
}

// What is forgiven isn't refused, and nothing else changes.
func TestForgive(t *testing.T) {
	spec, err := Read([]byte(small))
	if err != nil {
		t.Fatal(err)
	}
	s := New(spec)
	s.Forgive = map[Reason]bool{Query: true}
	for body, want := range map[string]int{`{"name":"x"}`: 201, `{}`: 422} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/zones", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if s.ServeHTTP(w, req); w.Code != want {
			t.Errorf("%s: got %d, want %d: %s", body, w.Code, want, w.Body)
		}
	}
}
