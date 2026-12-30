package schema

import (
	"fmt"
	"reflect"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// A nested attribute has the type on the wire that the plain one had.
func TestAListOfObjectsHasTheSameValues(t *testing.T) {
	disk := tftypes.Object{AttributeTypes: map[string]tftypes.Type{"id": tftypes.String}}
	for _, c := range []struct {
		schema string
		want   tftypes.Type
	}{
		{`{"type": "array", "items": {"properties": {"id": {"type": "string"}}}}`, tftypes.List{ElementType: disk}},
		{`{"type": "object", "additionalProperties": {"properties": {"id": {"type": "string"}}}}`, tftypes.Map{ElementType: disk}},
		{`{"allOf": [{"properties": {"id": {"type": "string"}}}]}`, disk},
		{`{"type": "array", "items": {"type": "array", "items": {"properties": {"id": {"type": "string"}}}}}`, tftypes.List{ElementType: tftypes.List{ElementType: disk}}},
	} {
		s := document(t, `{"Thing": {"properties": {"x": `+c.schema+`}}}`)["Thing"].Value
		if got := NewTranslator().BuildTopLevel(s, "x")[0].ValueType(); !got.Equal(c.want) {
			t.Errorf("%s: got %s, want %s", c.schema, got, c.want)
		}
	}
}

// The merge of what a create takes and what a read shows goes into the elements
// of a list: there too the API sets something by itself.
func TestTheMergeGoesIntoLists(t *testing.T) {
	s := document(t, `{
		"Create": {"properties": {"disks": {"type": "array", "items": {"required": ["name"], "properties": {"name": {"type": "string"}, "size": {"type": "integer"}}}}}},
		"Read": {"properties": {"disks": {"type": "array", "items": {"properties": {"name": {"type": "string"}, "size": {"type": "integer"}, "state": {"type": "string"}}}}}}}`)
	tr := NewTranslator()
	disks := MergeResourceAttributes(tr.BuildTopLevel(s["Create"].Value, "x"), tr.BuildTopLevel(s["Read"].Value, "x"))[0]
	if disks.NestedType == nil || disks.NestedType.Nesting != tfprotov6.SchemaObjectNestingModeList {
		t.Fatalf("%+v", disks)
	}
	var got []string
	for _, a := range disks.NestedType.Attributes {
		got = append(got, fmt.Sprintf("%s %v %v %v", a.Name, a.Required, a.Optional, a.Computed))
	}
	if want := []string{"name true false false", "size false true true", "state false false true"}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

// Who sets an attribute is known wherever an object is an attribute, a list of
// attributes or a map of them.
func TestWhoSetsWhatIsInAnObject(t *testing.T) {
	s := document(t, `{
		"Sub": {"properties": {"id": {"type": "string"}}},
		"Disk": {"allOf": [{"$ref": "#/components/schemas/Sub"}], "required": ["size"], "properties": {"size": {"type": "integer"}, "state": {"type": "string", "readOnly": true}}},
		"Thing": {"properties": {
			"list": {"type": "array", "items": {"$ref": "#/components/schemas/Disk"}},
			"map": {"type": "object", "additionalProperties": {"$ref": "#/components/schemas/Disk"}},
			"one": {"$ref": "#/components/schemas/Disk"},
			"only": {"allOf": [{"$ref": "#/components/schemas/Disk"}]}}}}`)["Thing"].Value
	single, list, dict := tfprotov6.SchemaObjectNestingModeSingle, tfprotov6.SchemaObjectNestingModeList, tfprotov6.SchemaObjectNestingModeMap
	for i, a := range NewTranslator().BuildTopLevel(s, "thing") {
		if want := []tfprotov6.SchemaObjectNestingMode{list, dict, single, single}[i]; a.NestedType == nil || a.NestedType.Nesting != want {
			t.Errorf("%s is no nested attribute, or has another nesting: %+v", a.Name, a)
			continue
		}
		var got []string
		for _, in := range a.NestedType.Attributes {
			got = append(got, fmt.Sprintf("%s %v %v %v", in.Name, in.Required, in.Optional, in.Computed))
		}
		if want := []string{"id false true false", "size true false false", "state false false true"}; !slices.Equal(got, want) {
			t.Errorf("%s: got %q, want %q", a.Name, got, want)
		}
	}
}
