package names

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/ubiquex/ubx-provider-dynamic/internal/schema"
)

func TestKeepHidden(t *testing.T) {
	tree := Tree{
		"id": {Real: "Id"}, "secret": {Real: "Secret", WriteOnly: true},
		"in": {Real: "In", Children: Tree{"a": {Real: "A"}, "secret": {Real: "Secret", WriteOnly: true}}},
	}
	e := func(id, secret any) map[string]any { return map[string]any{"id": id, "secret": secret} }
	type m = map[string]any
	for _, c := range []struct {
		what             string
		shown, had, want any
	}{
		{"nothing is known", m{"id": "1"}, m(nil), m{"id": "1", "secret": nil}},
		{"the API shows it after all", e("1", "new"), e("1", "old"), e("1", "new")},
		{"the create answers with something else of the name", m{"id": "1", "secret": "a text"}, m{"id": "1", "secret": m{"days": 1}}, m{"id": "1", "secret": m{"days": 1}}},
		{"an object of hidden things that the API leaves out", m{"id": "1"}, m{"in": m{"a": nil, "secret": "x"}}, m{"id": "1", "secret": nil, "in": m{"a": nil, "secret": "x"}}},
		{"an object that nobody wrote anything into", m{"id": "1"}, m{"in": m{"a": nil, "secret": nil}}, m{"id": "1", "secret": nil, "in": m{"a": nil, "secret": nil}}},
		{"an object that is gone", m{"id": "1"}, m{"in": m{"a": "1", "secret": "x"}}, m{"id": "1", "secret": nil}},
		{"another order", []any{m{"id": "2"}, m{"id": "1"}}, []any{e("1", "x"), e("2", "y")}, []any{e("2", "y"), e("1", "x")}},
		{"one more", []any{m{"id": "0"}, m{"id": "1"}}, []any{e("1", "x")}, []any{m{"id": "0"}, e("1", "x")}},
		{"one that was changed elsewhere", []any{m{"id": "1"}, m{"id": "3"}}, []any{e("1", "x"), e("2", "y")}, []any{e("1", "x"), e("3", "y")}},
		{"twice the same", []any{m{"id": "1"}, m{"id": "1"}}, []any{e("1", "x"), e("1", "y")}, []any{e("1", "x"), e("1", "y")}},
	} {
		if got := KeepHidden(c.shown, c.had, tree); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %v, want %v", c.what, got, c.want)
		}
	}
}

// Whatever has an attribute has a name: what is in a part of a part, in the
// elements of a list, and in the kinds of a thing.
func TestEveryAttributeHasItsName(t *testing.T) {
	doc, err := openapi3.NewLoader().LoadFromData([]byte(`{"openapi": "3.0.0", "info": {"title": "x", "version": "1"}, "paths": {}, "components": {"schemas": {
		"Base": {"properties": {"resourceID": {"type": "string"}}},
		"Middle": {"allOf": [{"$ref": "#/components/schemas/Base"}]},
		"Link": {"allOf": [{"$ref": "#/components/schemas/Middle"}], "discriminator": {"propertyName": "linkKind"}, "properties": {"linkKind": {"type": "string"}}},
		"Web": {"allOf": [{"$ref": "#/components/schemas/Link"}], "properties": {"typeProperties": {"properties": {"webURL": {"type": "string"}, "proxyOf": {"oneOf": [{"properties": {"at": {"properties": {"hostName": {"type": "string"}}}}}, {"properties": {"at": {"properties": {"portNo": {"type": "string"}}}}}]}}}}},
		"File": {"allOf": [{"$ref": "#/components/schemas/Link"}], "properties": {"typeProperties": {"properties": {"filePath": {"type": "string"}}}}},
		"Thing": {"properties": {"allLinks": {"type": "array", "items": {"$ref": "#/components/schemas/Link"}}, "byName": {"type": "object", "additionalProperties": {"$ref": "#/components/schemas/Middle"}}}}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	schema.FindKinds(doc)
	thing := doc.Components.Schemas["Thing"].Value
	types := map[string]tftypes.Type{}
	for _, a := range schema.NewTranslator().BuildTopLevel(thing, "thing") {
		types[a.Name] = a.ValueType()
	}
	tree := Of(thing, tftypes.Object{AttributeTypes: types}, false, func(*openapi3.SchemaRef, *Name) {})
	got, _ := json.Marshal(ToAPI(map[string]any{
		"all_links": []any{map[string]any{"resource_id": "a", "link_kind": "Web", "type_properties": map[string]any{"web_url": "b", "file_path": "c", "proxy_of": map[string]any{"at": map[string]any{"host_name": "e", "port_no": "f"}}}}},
		"by_name":   map[string]any{"my_own": map[string]any{"resource_id": "d"}},
	}, tree))
	want := `{"allLinks":[{"linkKind":"Web","resourceID":"a","typeProperties":{"filePath":"c","proxyOf":{"at":{"hostName":"e","portNo":"f"}},"webURL":"b"}}],"byName":{"my_own":{"resourceID":"d"}}}`
	if string(got) != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}
