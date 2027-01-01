package standin

import (
	"encoding/json"
	"strings"
	"testing"
)

// What the stand-in makes up is something that the API takes: nothing in an
// object that is to be empty, and nothing that the kind of thing can't have.
func TestWhatIsMadeUpIsAllowed(t *testing.T) {
	for what, c := range map[string]struct{ schema, want string }{
		"an empty object": {`{"type": "object", "maxProperties": 0}`, `{}`},
		"one without the other": {`{"properties": {"origin": {"type": "string"}, "from": {"type": "object", "nullable": true}}, "required": ["origin"],
			"not": {"required": ["from"], "properties": {"from": {"type": "object"}}}}`, `{"origin":"example"}`},
	} {
		var schema any
		if err := decode(c.schema, &schema); err != nil {
			t.Fatal(err)
		}
		spec := &Spec{shapes: map[string]*shape{}}
		if got, _ := json.Marshal(spec.fullest(schema)); string(got) != c.want {
			t.Errorf("%s: %s, want %s", what, got, c.want)
		}
	}
}

// An app for end users has to have OAuth enabled, and the other kind doesn't. So
// it is no change of the first to have it off. And a change has nothing that it
// doesn't take, also of what no create takes.
func TestAChangeIsOneThatTheThingCanHave(t *testing.T) {
	const app = `{"anyOf": [
		{"type": "object", "required": ["type", "users"], "properties": {"type": {"type": "string", "enum": ["end_user"]}, "users": {"type": "string"}, "oauth": {"type": "boolean", "enum": [true]}}},
		{"type": "object", "required": ["type"], "properties": {"type": {"type": "string", "enum": ["other"]}, "oauth": {"type": "boolean"}}}]}`
	const change = `{"type": "object", "properties": {"users": {"type": "string"}, "oauth": {"type": "boolean"}, "members": {"type": "array", "items": {"type": "object", "properties": {"value": {"type": "string"}}}}}}`
	const shown = `{"type": "object", "properties": {"type": {"type": "string"}, "users": {"type": "string"}, "oauth": {"type": "boolean"},
		"members": {"type": "array", "items": {"type": "object", "properties": {"display": {"type": "string"}, "value": {"type": "string"}}}}}}`
	content := func(schema string) string { return `{"content": {"application/json": {"schema": ` + schema + `}}}` }
	id := `"parameters": [{"name": "id", "in": "path", "required": true, "schema": {"type": "string"}}]`
	spec, err := Read([]byte(`{"openapi": "3.0.0", "paths": {"/rules/{id}": {
		"put": {` + id + `, "requestBody": ` + content(app) + `, "responses": {"200": ` + content(shown) + `}},
		"patch": {` + id + `, "requestBody": ` + content(change) + `, "responses": {"200": ` + content(shown) + `}},
		"get": {` + id + `, "responses": {"200": ` + content(shown) + `}}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	s := New(spec)
	if code, answer := send(s, "PUT", `{"type": "end_user", "users": "a", "oauth": true}`); code != 200 {
		t.Fatal(answer)
	}
	send(s, "GET", "")
	changes, why := s.Changes("/rules/{id}", Input{Body: map[string]any{"type": "end_user", "users": "a", "oauth": true}})
	if why != "" {
		t.Fatal(why)
	}
	var all []string
	for _, c := range changes {
		raw, _ := json.Marshal(c.Value)
		all = append(all, c.Path[0]+" "+string(raw))
	}
	if got, want := strings.Join(all, ", "), `users "a2", members [{"value":"example2"}]`; got != want {
		t.Errorf("the changes are %s, want %s", got, want)
	}
}

// A part of something hidden that can't be missing and is fixed: no patch can
// have it, and none can be without it. So there is no change of it.
func TestNoChangeOfWhatNoPatchCanHave(t *testing.T) {
	c, err := NewCloudControl([]byte(`{"AWS::Test::Pipe": {"typeName": "AWS::Test::Pipe",
 "properties": {"Name": {"type": "string"}, "Source": {"type": "object", "required": ["Queue"], "properties": {"Queue": {"type": "string"}, "Size": {"type": "integer"}}}},
 "required": ["Source"], "createOnlyProperties": ["/properties/Source/Queue"], "writeOnlyProperties": ["/properties/Source"],
 "primaryIdentifier": ["/properties/Name"], "handlers": {"create": {}, "read": {}, "update": {}, "delete": {}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	pipe := c.Type("AWS::Test::Pipe")
	in, err := pipe.Fullest("", "", "")
	if err != nil {
		t.Fatal(err)
	}
	pipe.had = in.Body
	if got, why := pipe.Changes("", in); len(got) > 0 || why != Missing {
		t.Errorf("the changes are %v, and the reason is %q", got, why)
	}
	if !pipe.unsendable("Source", in.Body["Source"]) || pipe.unsendable("Source", map[string]any{"Size": json.Number("1")}) {
		t.Error("only a source with a queue can't be sent")
	}
}
