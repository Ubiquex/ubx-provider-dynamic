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
    "responses": {"200": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/shown"}}}}}},
   "patch": {"requestBody": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/patch"}}}},
    "responses": {"200": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/shown"}}}}}},
   "get": {"responses": {"200": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/shown"}}}}}},
   "delete": {"responses": {"204": {}}}}},
 "components": {"schemas": {
  "patch": {"type": "object", "properties": {"location": {"type": "string"}, "tags": {"type": "object", "additionalProperties": {"type": "string"}}, "inner": {"type": "object", "properties": {"tier": {"type": "string"}, "size": {"type": "integer"}}}, "lock": {"type": "object", "properties": {"owner": {"type": "string"}, "note": {"type": "string"}}}}},
  "disk": {"type": "object", "required": ["location"], "properties": {
    "location": {"type": "string"}, "tags": {"type": "object", "additionalProperties": {"type": "string"}},
    "inner": {"type": "object", "properties": {"tier": {"type": "string", "default": "basic"}, "size": {"type": "integer"}}},
    "lock": {"type": "object", "required": ["owner"], "properties": {"owner": {"type": "string"}, "note": {"type": "string"}}}}},
  "shown": {"type": "object", "properties": {"location": {"type": "string"}, "tags": {"$ref": "#/components/schemas/disk/properties/tags"}, "inner": {"$ref": "#/components/schemas/disk/properties/inner"}}}
 }}}`

// What a request takes out is gone from the answers, and a PUT takes out what
// isn't in it.
func TestTakenOut(t *testing.T) {
	spec, err := Read([]byte(arm))
	if err != nil {
		t.Fatal(err)
	}
	asked(t, New(spec), []ask{
		{"a create", "PUT", `{"location":"x","tags":{"a":"1","b":"2"},"inner":{"tier":"big","size":3}}`, 200, `{"inner":{"size":3,"tier":"big"},"location":"x","tags":{"a":"1","b":"2"}}`},
		{"a null in a PUT", "PUT", `{"location":"x","inner":{"size":null}}`, 422, ""},
		{"a null for a key", "PATCH", `{"tags":{"a":null}}`, 200, `{"inner":{"size":3,"tier":"big"},"location":"x","tags":{"b":"2"}}`},
		{"a null inside, and there is a default", "PATCH", `{"inner":{"tier":null}}`, 200, `{"inner":{"size":3,"tier":"basic"},"location":"x","tags":{"b":"2"}}`},
		{"a null for what it can't be without", "PATCH", `{"location":null}`, 400, ""},
		{"half of an object that isn't there", "PATCH", `{"lock":{"note":"n"}}`, 400, ""},
		{"a PUT without the rest", "PUT", `{"location":"x","inner":{"tier":"big"}}`, 200, `{"inner":{"tier":"big"},"location":"x"}`},
		{"a read", "GET", "", 200, `{"inner":{"tier":"big"},"location":"x"}`},
		{"it comes back", "PATCH", `{"tags":{"c":"3"}}`, 200, `{"inner":{"tier":"big"},"location":"x","tags":{"c":"3"}}`},
	})
}

const login = `{
 "info": {"version": "1"}, "servers": [{"url": "https://management.azure.com"}],
 "paths": {"/servers/{name}": {
   "parameters": [{"name": "name", "in": "path", "required": true, "schema": {"type": "string"}}],
   "put": {"requestBody": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/new"}}}},
    "responses": {"200": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/server"}}}}}},
   "patch": {"requestBody": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/new"}}}},
    "responses": {"200": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/server"}}}}}},
   "get": {"responses": {"200": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/server"}}}}}},
   "delete": {"responses": {"204": {}}}}},
 "components": {"schemas": {
  "secret": {"type": "string"},
  "new": {"type": "object", "properties": {"place": {"type": "string"}, "size": {"type": "string"},
    "inner": {"type": "object", "required": ["password"], "properties": {"user": {"type": "string", "x-ms-mutability": ["create", "read"]}, "from": {"type": "string", "x-ms-mutability": ["create"]}, "password": {"$ref": "#/components/schemas/secret", "x-ms-secret": true}}}}},
  "server": {"allOf": [{"$ref": "#/components/schemas/new"}, {"type": "object", "properties": {"place": {"type": "string", "x-ms-mutability": ["create", "read"]}}}]}
 }}}`

// What only a create can set can't change, wherever the spec says so, and a
// secret is in no answer.
func TestFixedAndHidden(t *testing.T) {
	spec, err := Read([]byte(login))
	if err != nil {
		t.Fatal(err)
	}
	s := New(spec)
	in, err := s.Smallest("PUT", "/servers/{name}", "/servers/{name}")
	if err != nil || valueAt(in.Body, []string{"inner", "password"}) == nil {
		t.Errorf("the smallest input has no password: %v, %v", in.Body, err)
	}
	const shown = `{"inner":{"user":"u"},"place":"x","size":"s"}`
	asked(t, s, []ask{
		{"a create", "PUT", `{"place":"x","size":"s","inner":{"user":"u","from":"f","password":"made-up"}}`, 200, shown},
		{"the same again", "PUT", `{"place":"x","size":"s","inner":{"user":"u","from":"f","password":"made-up"}}`, 200, shown},
		{"without what is fixed", "PUT", `{"size":"s","inner":{"password":"made-up"}}`, 200, shown},
		{"another place", "PATCH", `{"place":"y"}`, 409, ""},
		{"another user", "PUT", `{"place":"x","size":"s","inner":{"user":"v","password":"made-up"}}`, 409, ""},
		{"no user", "PATCH", `{"inner":{"user":null,"password":"made-up"}}`, 409, ""},
		{"another origin, which isn't shown", "PATCH", `{"inner":{"from":"g","password":"made-up"}}`, 409, ""},
		{"another password", "PATCH", `{"inner":{"password":"made-up-2"}}`, 200, shown},
		{"a read", "GET", "", 200, shown},
	})
	if !s.Hides([]string{"inner", "password"}) || !s.Hides([]string{"inner", "from"}) || s.Hides([]string{"inner", "user"}) {
		t.Error("Hides doesn't know what is hidden")
	}
	for _, c := range mustChange(t, s, in) {
		if at := strings.Join(c.Path, "."); at != "size" {
			t.Errorf("%s is offered for a change", at)
		}
	}
	s.Mask = "****"
	asked(t, s, []ask{{"a read with a mask", "GET", "", 200, `{"inner":{"from":"****","password":"****","user":"u"},"place":"x","size":"s"}`}})
}

func mustChange(t *testing.T, s *Standin, in Input) []Change {
	t.Helper()
	all, reason := s.Changes("/servers/{name}", in)
	if reason != "" {
		t.Fatal(reason)
	}
	return all
}

type ask struct {
	does, method, body string
	status             int
	answer             string
}

// asked sends requests for one thing to the stand-in and compares the answers.
func asked(t *testing.T, s *Standin, all []ask) {
	t.Helper()
	at := strings.NewReplacer("{name}", "d").Replace(s.spec.routes[0].template)
	for _, c := range all {
		req := httptest.NewRequest(c.method, at, strings.NewReader(c.body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		s.ServeHTTP(w, req)
		if got := w.Body.String(); w.Code != c.status || c.answer != "" && got != c.answer {
			t.Errorf("%s: got %d and %s, want %d and %s", c.does, w.Code, got, c.status, c.answer)
		}
	}
}
