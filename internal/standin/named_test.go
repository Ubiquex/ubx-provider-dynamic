package standin

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Two things that are named in the body: one with its parent beside the name,
// and one whose name can change.
const named = `{"info": {"version": "1"}, "paths": {
 "/ns/{namespace}/maps": {"parameters": [{"name": "namespace", "in": "path", "required": true, "schema": {"type": "string"}}],
  "post": {"requestBody": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/map"}}}}, "responses": {"201": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/map"}}}}}}},
 "/ns/{namespace}/maps/{name}": {"parameters": [{"name": "namespace", "in": "path", "required": true, "schema": {"type": "string"}}, {"name": "name", "in": "path", "required": true, "schema": {"type": "string"}}],
  "get": {"responses": {"200": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/map"}}}}}},
  "put": {"requestBody": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/map"}}}}, "responses": {"200": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/map"}}}}}}},
 "/user/repos": {"post": {"requestBody": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/repo"}}}}, "responses": {"201": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/repo"}}}}}}},
 "/repos/{owner}/{repo}": {"parameters": [{"name": "owner", "in": "path", "required": true, "schema": {"type": "string"}}, {"name": "repo", "in": "path", "required": true, "schema": {"type": "string"}}],
  "get": {"responses": {"200": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/repo"}}}}}},
  "patch": {"requestBody": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/repo"}}}}, "responses": {"200": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/repo"}}}}}}}},
 "components": {"schemas": {"repo": {"type": "object", "properties": {"name": {"type": "string"}, "size": {"type": "integer"}}},
  "map": {"type": "object", "properties": {"data": {"type": "string"}, "metadata": {"type": "object", "properties": {"name": {"type": "string"}, "namespace": {"type": "string"}, "note": {"type": "string"}}}}}}}}`

func TestWhatABodyNames(t *testing.T) {
	spec, err := Read([]byte(named))
	if err != nil {
		t.Fatal(err)
	}
	s := New(spec)
	srv := httptest.NewServer(s)
	defer srv.Close()
	in, err := s.Smallest("POST", "/ns/{namespace}/maps", "/ns/{namespace}/maps/{name}")
	if err != nil {
		t.Fatal(err)
	}
	if m := asMap(in.Body["metadata"]); in.Path["namespace"] == "" || m["namespace"] != in.Path["namespace"] || m["name"] != in.Path["name"] {
		t.Errorf("the metadata of the smallest create is %v, and the address has %v", m, in.Path)
	}
	for _, c := range []struct {
		does, method, path, body string
		status                   int
	}{
		{"a namespace that isn't the one of the address", "POST", "/ns/n/maps", `{"metadata": {"name": "a", "namespace": "m"}}`, 400},
		{"the same one", "POST", "/ns/n/maps", `{"metadata": {"name": "a", "namespace": "n", "note": "x"}, "data": "d"}`, 201},
		{"none", "POST", "/ns/n/maps", `{"metadata": {"name": "b"}}`, 201},
		{"a read", "GET", "/ns/n/maps/a", "", 200},
	} {
		if status := statusOf(t, srv, c.method, c.path, c.body); status != c.status {
			t.Errorf("%s: %d, want %d", c.does, status, c.status)
		}
	}
	changes, _ := s.Changes("/ns/{namespace}/maps/{name}", in)
	var at []string
	for _, c := range changes {
		at = append(at, strings.Join(c.Path, "."))
	}
	if got := strings.Join(at, " "); got != "data metadata.note" {
		t.Errorf("what can change is %s, want data metadata.note", got)
	}

	for _, c := range []struct {
		does, method, path, body string
		status                   int
	}{
		{"a create", "POST", "/user/repos", `{"name": "a"}`, 201},
		{"a change", "PATCH", "/repos/octocat/a", `{"size": 2}`, 200},
		{"a read", "GET", "/repos/octocat/a", "", 200},
		{"a new name", "PATCH", "/repos/octocat/a", `{"name": "b"}`, 200},
		{"a read of the new name", "GET", "/repos/octocat/b", "", 200},
		{"a read of the old one", "GET", "/repos/octocat/a", "", 404},
	} {
		if status := statusOf(t, srv, c.method, c.path, c.body); status != c.status {
			t.Errorf("a repository, %s: %d, want %d", c.does, status, c.status)
		}
	}
}

func statusOf(t *testing.T, srv *httptest.Server, method, path, body string) int {
	t.Helper()
	req, err := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	return res.StatusCode
}
