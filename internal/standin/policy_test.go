package standin

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const aPolicy = `{"name": "jobs", "rootUrl": "https://jobs.googleapis.com/", "servicePath": "", "schemas": {
 "Policy": {"type": "object", "properties": {"version": {"type": "integer"}, "etag": {"type": "string"}, "bindings": {"type": "array", "items": {"type": "object"}}, "auditConfigs": {"type": "array", "items": {"type": "object"}}}},
 "Set": {"type": "object", "properties": {"policy": {"$ref": "Policy"}, "updateMask": {"type": "string"}}}},
 "resources": {"jobs": {"methods": {
  "getIamPolicy": {"httpMethod": "GET", "path": "v1/{+resource}:getIamPolicy", "flatPath": "v1/projects/{projectsId}/jobs/{jobsId}:getIamPolicy", "parameters": {"options.requestedPolicyVersion": {"type": "integer", "location": "query"}}, "response": {"$ref": "Policy"}},
  "setIamPolicy": {"httpMethod": "POST", "path": "v1/{+resource}:setIamPolicy", "flatPath": "v1/projects/{projectsId}/jobs/{jobsId}:setIamPolicy", "request": {"$ref": "Set"}, "response": {"$ref": "Policy"}}}}}}`

func TestAPolicyIsStrict(t *testing.T) {
	spec, err := ReadDiscovery([]byte(aPolicy))
	if err != nil {
		t.Fatal(err)
	}
	s := New(spec)
	srv := httptest.NewServer(s)
	defer srv.Close()
	ask := func(method, path, body string) (int, string) {
		t.Helper()
		req, _ := http.NewRequest(method, srv.URL+"/v1/projects/p/jobs/j:"+path, strings.NewReader(body))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		out, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(out)
	}
	const asked, set = "getIamPolicy?options.requestedPolicyVersion=3", "setIamPolicy"
	tag := func() string {
		var p struct{ Etag string }
		_, out := ask("GET", asked, "")
		_ = json.Unmarshal([]byte(out), &p)
		return p.Etag
	}
	if _, out := ask("GET", "getIamPolicy", ""); !strings.Contains(out, "roles/viewer_withcond_") || strings.Contains(out, "until spring") {
		t.Errorf("who doesn't ask for conditions sees %s", out)
	}
	if _, out := ask("GET", asked, ""); strings.Contains(out, "_withcond_") || !strings.Contains(out, "until spring") {
		t.Errorf("who asks for conditions sees %s", out)
	}
	one := func(role, who string) string {
		return `"bindings": [{"role": "` + role + `", "members": ["` + who + `"]}]`
	}
	for _, c := range []struct {
		does, policy string
		status       int
		reason       Reason
	}{
		{"no etag", one("roles/viewer", "allUsers"), 400, Header},
		{"an old etag", `"etag": "old", ` + one("roles/viewer", "allUsers"), 409, Header},
		{"a short role", `ETAG, ` + one("viewer", "allUsers"), 400, Value},
		{"what stands for a role with a condition", `ETAG, ` + one("roles/viewer_withcond_5b8c", "allUsers"), 400, Value},
		{"somebody without a kind", `ETAG, ` + one("roles/viewer", "eve@example.com"), 400, Value},
		{"a binding for nobody", `ETAG, "bindings": [{"role": "roles/viewer", "members": []}]`, 400, Value},
		{"a field that no policy has", `ETAG, "colour": "red"`, 400, Unknown},
		{"a good one", `ETAG, "somethingNew": {}, ` + one("roles/viewer", "user:Eve@Example.com"), 200, ""},
	} {
		status, out := ask("POST", set, `{"policy": {`+strings.ReplaceAll(c.policy, "ETAG", `"etag": "`+tag()+`"`)+`}}`)
		log := s.Log()
		if status != c.status || log[len(log)-1].Reason != c.reason {
			t.Errorf("%s: %d %s, want %d %q", c.does, status, out, c.status, c.reason)
		}
	}
	if _, out := ask("GET", asked, ""); !strings.Contains(out, "user:eve@example.com") {
		t.Errorf("Google writes an email in small letters, and here is %s", out)
	}

	// A write with an old version loses the conditions of everybody.
	with := `{"policy": {"version": VERSION, "etag": "ETAG", "bindings": [{"role": "roles/viewer", "members": ["allUsers"], "condition": {"title": "a", "expression": "true"}}]}}`
	for version, keeps := range map[string]bool{"1": false, "3": true} {
		_, out := ask("POST", set, strings.NewReplacer("VERSION", version, "ETAG", tag()).Replace(with))
		if strings.Contains(out, "condition") != keeps {
			t.Errorf("version %s: %s", version, out)
		}
	}

	// Somebody else comes first, once.
	old := tag()
	s.Meddle(1)
	write := `{"policy": {"etag": "ETAG", ` + one("roles/viewer", "allUsers") + `}}`
	if status, _ := ask("POST", set, strings.ReplaceAll(write, "ETAG", old)); status != 409 {
		t.Errorf("a write after somebody else's has the status %d", status)
	}
	if status, _ := ask("POST", set, strings.ReplaceAll(write, "ETAG", tag())); status != 200 {
		t.Errorf("the next one has the status %d", status)
	}
}
