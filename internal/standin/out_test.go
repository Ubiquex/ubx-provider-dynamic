package standin

import (
	"net/http/httptest"
	"strings"
	"testing"
)

const arm = `{
 "info": {"version": "1"}, "servers": [{"url": "https://management.azure.com"}],
 "paths": {"/disks/{name}": {
   "parameters": [{"name": "name", "in": "path", "required": true, "schema": {"type": "string"}}],
   "put": {"requestBody": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/disk"}}}},
    "responses": {"200": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/disk"}}}}}},
   "patch": {"requestBody": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/patch"}}}},
    "responses": {"200": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/disk"}}}}}},
   "get": {"responses": {"200": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/disk"}}}}}},
   "delete": {"responses": {"204": {}}}}},
 "components": {"schemas": {
  "patch": {"type": "object", "properties": {"location": {"type": "string"}, "tags": {"type": "object", "additionalProperties": {"type": "string"}}, "inner": {"type": "object", "properties": {"tier": {"type": "string"}, "size": {"type": "integer"}}}}},
  "disk": {"type": "object", "required": ["location"], "properties": {
    "location": {"type": "string"}, "tags": {"type": "object", "additionalProperties": {"type": "string"}},
    "inner": {"type": "object", "properties": {"tier": {"type": "string", "default": "basic"}, "size": {"type": "integer"}}}}}
 }}}`

// What a request takes out is gone from the answers, and a PUT takes out what
// isn't in it.
func TestTakenOut(t *testing.T) {
	spec, err := Read([]byte(arm))
	if err != nil {
		t.Fatal(err)
	}
	s := New(spec)
	for _, c := range []struct {
		does, method, body string
		status             int
		answer             string
	}{
		{"a create", "PUT", `{"location":"x","tags":{"a":"1","b":"2"},"inner":{"tier":"big","size":3}}`, 200, `{"inner":{"size":3,"tier":"big"},"location":"x","tags":{"a":"1","b":"2"}}`},
		{"a null in a PUT", "PUT", `{"location":"x","inner":{"size":null}}`, 422, ""},
		{"a null for a key", "PATCH", `{"tags":{"a":null}}`, 200, `{"inner":{"size":3,"tier":"big"},"location":"x","tags":{"b":"2"}}`},
		{"a null inside, and there is a default", "PATCH", `{"inner":{"tier":null}}`, 200, `{"inner":{"size":3,"tier":"basic"},"location":"x","tags":{"b":"2"}}`},
		{"a null for what it can't be without", "PATCH", `{"location":null}`, 400, ""},
		{"a PUT without the rest", "PUT", `{"location":"x","inner":{"tier":"big"}}`, 200, `{"inner":{"tier":"big"},"location":"x"}`},
		{"a read", "GET", "", 200, `{"inner":{"tier":"big"},"location":"x"}`},
		{"it comes back", "PATCH", `{"tags":{"c":"3"}}`, 200, `{"inner":{"tier":"big"},"location":"x","tags":{"c":"3"}}`},
	} {
		req := httptest.NewRequest(c.method, "/disks/d", strings.NewReader(c.body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		s.ServeHTTP(w, req)
		if got := w.Body.String(); w.Code != c.status || c.answer != "" && got != c.answer {
			t.Errorf("%s: got %d and %s, want %d and %s", c.does, w.Code, got, c.status, c.answer)
		}
	}
}
