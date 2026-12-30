package dynserver

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// The elements of a list can be a text and a number. terraform-plugin-go panics
// for a list with two types, so the list is open as a whole, and so is a map.
func TestElementsOfDifferentTypes(t *testing.T) {
	has := thing(hasSize + `, "values": {"type": "array", "items": {}}, "labels": {"type": "object", "additionalProperties": {}}`)
	x := newAPI(t, made("thing_id", "string", has, thing(hasID+`, `+hasSize+`, "values": {"type": "array", "items": {}}, "labels": {"type": "object", "additionalProperties": {}}`), thing(hasID+`, `+hasSize+`, "values": {"type": "array", "items": {}}, "labels": {"type": "object", "additionalProperties": {}}`)))
	for _, a := range x.rt.Schema.Block.Attributes {
		if (a.Name == "values" || a.Name == "labels") && !a.Type.Is(tftypes.DynamicPseudoType) {
			t.Errorf("%s is a %s", a.Name, a.Type)
		}
	}
	x.answers(200, `{"id": "a7", "size": 1, "values": ["a", 2, {"b": true}], "labels": {"a": "x", "b": 3}}`)
	in := object{"org": "mine", "size": 1, "thing_id": "?", "id": "?", "values": []any{"a", 2, object{"b": true}}, "labels": object{"a": "x", "b": 3}}
	state := x.must(nil, in)
	x.was(request{"POST", "/o/mine/things", `{"size": 1, "values": ["a", 2, {"b": true}], "labels": {"a": "x", "b": 3}}`})
	equal(t, "the state", state, x.with(in, object{"thing_id": "a7", "id": "a7"}))
	x.answers(200, `{"id": "a7", "size": 1, "values": [5, "a"], "labels": {"a": "x"}}`)
	state = x.must(state, x.with(state, object{"values": []any{5, "a"}, "labels": object{"a": "x"}}))
	equal(t, "the values after a change", state["values"], []any{5, "a"})
}
