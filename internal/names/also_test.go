package names

import (
	"reflect"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/ubiquex/ubx-provider-dynamic/internal/schema"
)

// Datadog's users have created_at and its incident types createdAt, and a list has
// both. That is one attribute, and a read finds either.
func TestTwoNamesForOneAttribute(t *testing.T) {
	user := openapi3.NewObjectSchema().WithProperty("created_at", openapi3.NewStringSchema())
	kind := openapi3.NewObjectSchema().WithProperty("createdAt", openapi3.NewStringSchema()).WithProperty("name", openapi3.NewStringSchema())
	thing := openapi3.NewObjectSchema().WithProperty("included", openapi3.NewArraySchema().WithItems(&openapi3.Schema{OneOf: openapi3.SchemaRefs{{Value: user}, {Value: kind}}}))
	attrs := schema.NewTranslator().BuildTopLevel(thing, "thing")
	if in := attrs[0].NestedType.Attributes; len(in) != 2 || in[0].Name != "created_at" || in[1].Name != "name" {
		t.Fatalf("the attributes are %+v", in)
	}
	tree := Of(thing, tftypes.Object{AttributeTypes: map[string]tftypes.Type{"included": attrs[0].ValueType()}}, true, func(*openapi3.SchemaRef, *Name) {})
	type m = map[string]any
	got := ToAttributes(m{"included": []any{m{"createdAt": "1", "name": "a"}, m{"created_at": "2"}, m{"createdAt": nil, "created_at": "3"}, m{"name": "b"}}}, tree)
	want := m{"included": []any{m{"created_at": "1", "name": "a"}, m{"created_at": "2"}, m{"created_at": "3"}, m{"name": "b"}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v", got)
	}
}

// Of two that are one attribute, the one that somebody can set is what is sent.
func TestTheOneThatCanBeSetCounts(t *testing.T) {
	shown := openapi3.NewBoolSchema()
	shown.ReadOnly = true
	slack := openapi3.NewObjectSchema().WithProperty("IsValidated", shown)
	kik := openapi3.NewObjectSchema().WithProperty("isValidated", openapi3.NewBoolSchema())
	thing := openapi3.NewObjectSchema().WithProperty("properties", &openapi3.Schema{OneOf: openapi3.SchemaRefs{{Value: slack}, {Value: kik}}})
	attrs := schema.NewTranslator().BuildTopLevel(thing, "thing")
	if in := attrs[0].NestedType.Attributes; len(in) != 1 || !in[0].Optional {
		t.Fatalf("the attributes are %+v", in)
	}
	n := Of(thing, tftypes.Object{AttributeTypes: map[string]tftypes.Type{"properties": attrs[0].ValueType()}}, false, func(*openapi3.SchemaRef, *Name) {})["properties"].Children["is_validated"]
	if n.Real != "isValidated" || !reflect.DeepEqual(n.Also, []string{"IsValidated"}) {
		t.Errorf("the name is %+v", n)
	}
}
