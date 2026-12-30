package standin

import (
	"encoding/json"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

const rules = `{"openapi": "3.0.0", "paths": {
	"/rules/{id}": {
		"put": {"parameters": [{"name": "id", "in": "path", "required": true, "schema": {"type": "string"}}],
			"requestBody": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/Rule"}}}}, "responses": {"200": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/Rule"}}}}}},
		"get": {"parameters": [{"name": "id", "in": "path", "required": true, "schema": {"type": "string"}}], "responses": {"200": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/Rule"}}}}}}}},
	"components": {"schemas": {
		"Rule": {"type": "object", "discriminator": {"propertyName": "kind"}, "required": ["kind"], "properties": {"kind": {"type": "string"}, "name": {"type": "string"}}},
		"FusionRule": {"x-ms-discriminator-value": "Fusion", "allOf": [{"$ref": "#/components/schemas/Rule"}], "required": ["template"], "properties": {"template": {"type": "string"}, "level": {"type": "string", "readOnly": true}}},
		"PlannedRule": {"allOf": [{"$ref": "#/components/schemas/Rule"}], "required": ["query"], "properties": {"query": {"type": "string"}, "level": {"type": "string"}}},
		"Often": {"allOf": [{"$ref": "#/components/schemas/PlannedRule"}], "properties": {"every": {"type": "integer"}}}}}}`

func theRules(t *testing.T) *Standin {
	t.Helper()
	spec, err := Read([]byte(rules))
	if err != nil {
		t.Fatal(err)
	}
	return New(spec)
}

func send(s *Standin, method, body string) (int, string) {
	req, w := httptest.NewRequest(method, "/rules/a", strings.NewReader(body)), httptest.NewRecorder()
	req.Header.Set("Content-Type", "application/json")
	s.ServeHTTP(w, req)
	return w.Code, w.Body.String()
}

// What the stand-in sends is one kind, with the value that says which.
func TestAValueIsOneOfTheKinds(t *testing.T) {
	s := theRules(t)
	for _, c := range []struct {
		make func(any) any
		want string
	}{
		{s.spec.smallest, `{"kind":"Fusion","template":"example"}`},
		{s.spec.fullest, `{"kind":"Fusion","name":"example","template":"example"}`},
		{s.spec.full, `{"kind":"Fusion","level":"example","name":"example","template":"example"}`},
	} {
		if got, _ := json.Marshal(c.make(map[string]any{"$ref": "#/components/schemas/Rule"})); string(got) != c.want {
			t.Errorf("got %s, want %s", got, c.want)
		}
	}
	// As a part of a kind the base has nothing of the other kinds.
	if got, _ := json.Marshal(s.spec.full(map[string]any{"$ref": "#/components/schemas/PlannedRule"})); string(got) != `{"kind":"example","level":"example","name":"example","query":"example"}` {
		t.Errorf("a planned rule is %s", got)
	}
}

func TestTheKindsAndTheirValues(t *testing.T) {
	got := theRules(t).spec.kinds()["#/components/schemas/Rule"]
	want := []aKind{{"#/components/schemas/FusionRule", "Fusion"}, {"#/components/schemas/Often", "Often"}, {"#/components/schemas/PlannedRule", "PlannedRule"}}
	if !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

// A request has to be right for the kind that it says it is.
func TestAWrongKindIsRefused(t *testing.T) {
	s := theRules(t)
	s.Reset()
	for body, want := range map[string]int{
		`{"kind":"Fusion","template":"x"}`:             200,
		`{"kind":"PlannedRule","query":"x"}`:           200,
		`{"kind":"Often","query":"x","every":1}`:       200,
		`{"kind":"PlannedRule","template":"x"}`:        422, // without its query
		`{"kind":"Fusion","template":"x","level":"x"}`: 422, // only for reading in this kind
		`{"kind":"Unheard","template":"x"}`:            422,
	} {
		if code, answer := send(s, "PUT", body); code != want {
			t.Errorf("%s: %d, want %d: %s", body, code, want, answer)
		}
	}
}

// A change stays in the kind that the thing is.
func TestAChangeKeepsTheKind(t *testing.T) {
	for _, c := range []struct {
		body map[string]any
		want string // what a change can touch
	}{
		{map[string]any{"kind": "PlannedRule", "query": "x"}, "level name query"},
		{map[string]any{"kind": "Fusion", "template": "x"}, "name template"},
	} {
		s := theRules(t)
		s.Reset()
		body, _ := json.Marshal(c.body)
		if code, answer := send(s, "PUT", string(body)); code != 200 {
			t.Fatal(answer)
		}
		send(s, "GET", "")
		changes, why := s.Changes("/rules/{id}", Input{Body: c.body})
		if len(changes) == 0 {
			t.Fatal(why)
		}
		for _, change := range changes {
			t.Log(change.Path, change.Value)
			if !slices.Contains(strings.Fields(c.want), change.Path[0]) {
				t.Errorf("%s: a change of %v to %v", c.body["kind"], change.Path, change.Value)
			}
		}
	}
}

// The API makes up no entry of a list or a map that needs a secret.
func TestWhatOnlyTheUserMakes(t *testing.T) {
	spec, err := Read([]byte(`{"openapi": "3.0.0", "paths": {}, "components": {"schemas": {
		"Login": {"type": "object", "required": ["password"], "properties": {"name": {"type": "string"}, "password": {"type": "string", "writeOnly": true}}},
		"Thing": {"type": "object", "properties": {
			"logins": {"type": "array", "items": {"$ref": "#/components/schemas/Login"}},
			"byName": {"type": "object", "additionalProperties": {"$ref": "#/components/schemas/Login"}},
			"tags": {"type": "array", "items": {"type": "string"}}}}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	thing := map[string]any{"$ref": "#/components/schemas/Thing"}
	if got, _ := json.Marshal(spec.full(thing)); string(got) != `{"byName":{},"logins":[],"tags":["example"]}` {
		t.Errorf("the API shows %s", got)
	}
	if got, _ := json.Marshal(spec.fullest(thing)); string(got) != `{"byName":{"example":{"name":"example","password":"example"}},"logins":[{"name":"example","password":"example"}],"tags":["example"]}` {
		t.Errorf("a user sends %s", got)
	}
}
