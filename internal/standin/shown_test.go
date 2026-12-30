package standin

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
)

// boxes is an API that answers with more, and in another form, than it takes.
const boxes = `{
 "info": {"version": "1"}, "servers": [{"url": "https://api.example.com"}],
 "paths": {
  "/boxes": {"post": {"requestBody": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/asked"}}}},
    "responses": {"201": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/shown"}}}}}}},
  "/boxes/{box_id}": {
   "parameters": [{"name": "box_id", "in": "path", "required": true, "schema": {"type": "string"}}],
   "get": {"responses": {"200": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/shown"}}}}}},
   "patch": {"requestBody": {"content": {"application/json": {"schema": {"anyOf": [
     {"type": "object", "properties": {"region": {"type": "string"}}},
     {"type": "object", "properties": {"parts": {"$ref": "#/components/schemas/parts"}}}]}}}},
    "responses": {"200": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/shown"}}}}}},
   "delete": {"responses": {"204": {}}}}},
 "components": {"schemas": {
  "parts": {"type": "array", "items": {"type": "object", "properties": {"on": {"type": "boolean"}, "code": {"type": "string"}}}},
  "asked": {"type": "object", "properties": {"region": {"type": "string"}, "owners": {"type": "array", "items": {"type": "string"}}, "parts": {"$ref": "#/components/schemas/parts"}}},
  "shown": {"type": "object", "properties": {
    "id": {"type": "integer"},
    "region": {"type": "object", "properties": {"slug": {"type": "string"}, "name": {"type": "string"}}},
    "owners": {"type": "array", "items": {"type": "object", "properties": {"id": {"type": "integer"}, "login": {"type": "string"}, "name": {"type": "string"}}}},
    "parts": {"type": "array", "items": {"type": "object", "properties": {"on": {"type": "boolean"}, "size": {"type": "integer"}}}}}}}}}`

func boxesAPI(t *testing.T) *Standin {
	t.Helper()
	spec, err := Read([]byte(boxes))
	if err != nil {
		t.Fatal(err)
	}
	return New(spec)
}

// ask sends one request and gives back the answer.
func (s *Standin) ask(t *testing.T, method, path, body string, status int) map[string]any {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	if s.ServeHTTP(w, req); w.Code != status {
		t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
	}
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return out
}

func TestAnAnswerInAnotherForm(t *testing.T) {
	s := boxesAPI(t)
	made := s.ask(t, "POST", "/boxes", `{"region": "nyc", "owners": ["mona", "lisa"], "parts": [{"on": true, "code": "c"}]}`, 201)
	at := "/boxes/" + fmt.Sprint(made["id"])
	is := func(what string, path string, want string) {
		t.Helper()
		answer, _ := json.Marshal(s.ask(t, "GET", at, "", 200)[path])
		if string(answer) != want {
			t.Errorf("%s: %s is %s, want %s", what, path, answer, want)
		}
	}
	is("a region by its slug", "region", `{"name":"example","slug":"nyc"}`)
	is("two owners by their login", "owners", `[{"id":1,"login":"mona","name":"example"},{"id":1,"login":"lisa","name":"example"}]`)

	// What only another branch has isn't lost.
	s.ask(t, "PATCH", at, `{"region": "ams", "parts": [{"on": false, "code": "c"}]}`, 200)
	is("a change", "region", `{"name":"example","slug":"ams"}`)
	is("a change", "parts", `[{"on":false}]`) // the code is never shown
}

// Somebody who changes an element of a list writes all of it, the code that no
// answer has too.
func TestAChangeOfAListHasWhatWasSent(t *testing.T) {
	s := boxesAPI(t)
	in := Input{Body: map[string]any{"parts": []any{map[string]any{"on": true, "code": "c"}}}, Path: map[string]string{}, Param: "box_id"}
	made := s.ask(t, "POST", "/boxes", `{"parts": [{"on": true, "code": "c"}]}`, 201)
	s.ask(t, "GET", "/boxes/"+fmt.Sprint(made["id"]), "", 200)
	changes, reason := s.Changes("/boxes/{box_id}", in)
	for _, c := range changes {
		if c.Path[0] == "parts" {
			if got, _ := json.Marshal(c.Value); string(got) != `[{"code":"c","on":false}]` {
				t.Errorf("the change is %s", got)
			}
			return
		}
	}
	t.Errorf("no change of the parts: %v %s", changes, reason)
}
