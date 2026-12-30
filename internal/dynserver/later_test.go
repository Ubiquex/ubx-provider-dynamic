package dynserver

import (
	"strings"
	"testing"
)

// What only a change takes has an attribute, and a create that has it is refused.
func TestAPropertyThatOnlyAChangeTakes(t *testing.T) {
	takes := thing(hasSize + `, "rule": ` + thing(`"a": {"type": "string"}`))
	shown := thing(hasID + `, ` + hasSize + `, "archived": {"type": "boolean"}, "state": {"type": "string", "readOnly": true}, "owner": ` + thing(hasID) + `, "rule": ` + thing(`"a": {"type": "string"}, "b": {"type": "string"}`))
	changes := `{"type": "object", "required": ["archived"], "properties": {` + hasID + `, ` + hasSize + `, "archived": {"type": "boolean"}, "state": {"type": "string"}, "owner": {"type": "string"}, "new_thing_id": {"type": "string"}, "note": {"type": "string"}, "rule": ` + thing(`"a": {"type": "string"}, "b": {"type": "string"}`) + `}}`
	spec := made("thing_id", "string", takes, shown, shown)
	spec = strings.Replace(spec, `"patch": {"requestBody": {"content": {"application/json": {"schema": `+takes, `"patch": {"requestBody": {"content": {"application/json": {"schema": `+changes, 1)
	x := newAPI(t, spec)
	can := map[string]bool{}
	for _, a := range x.rt.Schema.Block.Attributes {
		can[a.Name] = a.Optional || a.Required
		if a.Name == "archived" && a.Required {
			t.Error("archived is required, and a create doesn't take it")
		}
	}
	// The API gives the ID, it says that it sets the state, it shows an object
	// as the owner, and with another ID the state would have the old one.
	equal(t, "what a user can set", can, map[string]bool{"archived": true, "id": false, "note": true, "org": true, "owner": false, "rule": true, "size": true, "state": false, "thing_id": false})

	for what, more := range map[string]object{"archived": {"archived": true}, "note": {"note": "x"}, "rule.b": {"rule": object{"a": "1", "b": "2"}}} {
		x.answers(200, `{"id": "a7"}`)
		_, refused := x.apply(nil, x.with(object{"org": "mine", "size": 1, "thing_id": "?"}, more))
		if !strings.Contains(refused, what) || !strings.Contains(refused, "Nothing was sent") || len(x.got) > 0 {
			t.Errorf("a create with %s says %q, and the API got %v", what, refused, x.got)
		}
	}
	x.answers(200, `{"id": "a7", "size": 1, "archived": false, "rule": {"a": "1"}}`)
	state := x.must(nil, object{"org": "mine", "size": 1, "thing_id": "?", "id": "?", "archived": "?", "rule": object{"a": "1"}})
	x.was(request{"POST", "/o/mine/things", `{"size": 1, "rule": {"a": "1"}}`})
	x.answers(200, `{"id": "a7", "size": 1, "archived": true, "rule": {"a": "1", "b": "2"}}`)
	state = x.must(state, x.with(state, object{"archived": true, "note": "x", "rule": object{"a": "1", "b": "2"}}))
	x.was(request{"PATCH", "/o/mine/things/a7", `{"archived": true, "note": "x", "rule": {"a": "1", "b": "2"}}`})
	equal(t, "the state", state, object{"org": "mine", "thing_id": "a7", "id": "a7", "size": 1, "archived": true, "note": "x", "rule": object{"a": "1", "b": "2"}})
}

// The account_id that Cloudflare shows for a query is a number, and the one in
// the path a text.
func TestANumberUnderTheNameOfAParameter(t *testing.T) {
	shown := thing(hasID + `, "org": {"type": "integer"}, ` + hasSize)
	x := newAPI(t, made("thing_id", "string", thing(hasSize), shown, shown))
	x.answers(200, `{"id": "a7", "org": 5, "size": 1}`)
	state := x.must(nil, object{"org_path": "mine", "size": 1, "thing_id": "?", "id": "?", "org": "?"})
	x.was(request{"POST", "/o/mine/things", `{"size": 1}`})
	equal(t, "the state", state, object{"org_path": "mine", "org": 5, "thing_id": "a7", "id": "a7", "size": 1})
}
