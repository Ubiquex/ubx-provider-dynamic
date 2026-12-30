package schema

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// document has the schemas of a spec.
func document(t *testing.T, schemas string) openapi3.Schemas {
	t.Helper()
	doc, err := openapi3.NewLoader().LoadFromData([]byte(`{"openapi": "3.0.0", "info": {"title": "x", "version": "1"}, "paths": {}, "components": {"schemas": ` + schemas + `}}`))
	if err != nil {
		t.Fatal(err)
	}
	return doc.Components.Schemas
}

// outline is every attribute, however deep, with its type.
func outline(t tftypes.Type, at string) []string {
	var out []string
	switch t := t.(type) {
	case tftypes.List:
		return outline(t.ElementType, at+"[]")
	case tftypes.Map:
		return outline(t.ElementType, at+"{}")
	case tftypes.Object:
		for _, name := range slices.Sorted(maps.Keys(t.AttributeTypes)) {
			out = append(out, outline(t.AttributeTypes[name], strings.TrimPrefix(at+"."+name, "."))...)
		}
		return out
	}
	return []string{at + " " + strings.TrimPrefix(t.String(), "tftypes.")}
}

func build(s *openapi3.Schema) tftypes.Type {
	return objectValueType(NewTranslator().BuildTopLevel(s, "thing"))
}

func TestEveryPropertyHasAnAttribute(t *testing.T) {
	for name, c := range map[string]struct {
		schemas string
		want    []string
	}{
		"a part of a part": {`{
			"Base": {"properties": {"id": {"type": "string", "readOnly": true}}},
			"Middle": {"allOf": [{"$ref": "#/components/schemas/Base"}], "required": ["tier"], "properties": {"tier": {"type": "string"}}},
			"Thing": {"allOf": [{"$ref": "#/components/schemas/Middle"}], "properties": {"own": {"type": "boolean"}}}}`,
			[]string{"id String", "own Bool", "tier String"}},

		"a part beside own properties, wherever an object can be": {`{
			"Sub": {"properties": {"id": {"type": "string"}}},
			"Disk": {"allOf": [{"$ref": "#/components/schemas/Sub"}], "required": ["size"], "properties": {"size": {"type": "integer"}, "state": {"type": "string", "readOnly": true}}},
			"Thing": {"properties": {
				"one": {"$ref": "#/components/schemas/Disk"},
				"only": {"allOf": [{"$ref": "#/components/schemas/Disk"}]},
				"list": {"type": "array", "items": {"$ref": "#/components/schemas/Disk"}},
				"map": {"type": "object", "additionalProperties": {"$ref": "#/components/schemas/Disk"}}}}}`,
			[]string{"list[].id String", "list[].size Number", "list[].state String", "map{}.id String", "map{}.size Number", "map{}.state String", "one.id String", "one.size Number", "one.state String", "only.id String", "only.size Number", "only.state String"}},

		"a branch that is put together from parts": {`{
			"Base": {"properties": {"port": {"type": "integer"}}},
			"Web": {"allOf": [{"$ref": "#/components/schemas/Base"}, {"properties": {"path": {"type": "string"}, "rule": {"properties": {"a": {"type": "string"}}}}}]},
			"Mail": {"allOf": [{"$ref": "#/components/schemas/Base"}, {"properties": {"from": {"type": "string"}, "rule": {"properties": {"b": {"type": "string"}}}}}]},
			"Thing": {"properties": {"check": {"oneOf": [{"$ref": "#/components/schemas/Web"}, {"$ref": "#/components/schemas/Mail"}]}}}}`,
			[]string{"check.from String", "check.path String", "check.port Number", "check.rule.a String", "check.rule.b String"}},

		// The value of the first of two branches that list their properties has
		// counted before, and it still does.
		"the same property in two branches": {`{
			"Thing": {"properties": {"either": {"oneOf": [{"properties": {"a": {"type": "integer"}, "x": {"properties": {"p": {"type": "string"}}}}}, {"properties": {"a": {"type": "string"}, "x": {"properties": {"q": {"type": "string"}}}}}]}}}}`,
			[]string{"either.a Number", "either.x.p String"}},

		// Its own, then the nearest part, then the later one.
		"the same property in two parts": {`{
			"Deep": {"properties": {"own": {"type": "integer"}, "near": {"type": "integer"}}},
			"First": {"properties": {"later": {"type": "integer"}, "near": {"type": "string"}}},
			"Second": {"allOf": [{"$ref": "#/components/schemas/Deep"}], "properties": {"later": {"type": "string"}}},
			"Thing": {"allOf": [{"$ref": "#/components/schemas/First"}, {"$ref": "#/components/schemas/Second"}], "properties": {"own": {"type": "string"}}}}`,
			[]string{"later String", "near String", "own String"}},

		// An object without properties says nothing of what is in it.
		"a list that is inside itself": {`{
			"Group": {"properties": {"name": {"type": "string"}, "groups": {"type": "array", "items": {"$ref": "#/components/schemas/Group"}}}},
			"Thing": {"properties": {"groups": {"type": "array", "items": {"$ref": "#/components/schemas/Group"}}}}}`,
			[]string{"groups[].groups DynamicPseudoType", "groups[].name String"}},

		"a list in a list that is inside itself": {`{
			"Group": {"properties": {"name": {"type": "string"}, "groups": {"type": "array", "items": {"type": "array", "items": {"$ref": "#/components/schemas/Group"}}}}},
			"Thing": {"properties": {"group": {"$ref": "#/components/schemas/Group"}}}}`,
			[]string{"group.groups[] DynamicPseudoType", "group.name String"}},

		"a part that says what a value is": {`{
			"ID": {"type": "string", "enum": ["a"]},
			"Tags": {"type": "object", "additionalProperties": {"type": "string"}},
			"Thing": {"properties": {"id": {"allOf": [{"$ref": "#/components/schemas/ID"}], "description": "x"}, "tags": {"allOf": [{"$ref": "#/components/schemas/Tags"}]}}}}`,
			[]string{"id String", "tags{} String"}},
	} {
		t.Run(name, func(t *testing.T) {
			if got := outline(build(document(t, c.schemas)["Thing"].Value), ""); !slices.Equal(got, c.want) {
				t.Errorf("got\n\t%s\nwant\n\t%s", strings.Join(got, "\n\t"), strings.Join(c.want, "\n\t"))
			}
		})
	}
}

// The signals and the attributes are about the same properties.
func TestSignalsOfEveryProperty(t *testing.T) {
	s := document(t, `{
		"Base": {"properties": {"tier": {"type": "string", "enum": ["a", "b"]}}},
		"Middle": {"allOf": [{"$ref": "#/components/schemas/Base"}]},
		"Thing": {"properties": {"kind": {"description": "x", "allOf": [{"$ref": "#/components/schemas/Kind"}]}, "disks": {"type": "array", "items": {"allOf": [{"$ref": "#/components/schemas/Middle"}], "properties": {"size": {"type": "integer", "minimum": 1}}}}}},
		"Kind": {"type": "string", "enum": ["a"]}}`)["Thing"].Value
	all := CollectSignals(s)
	if all["kind"] == nil || len(all["kind"].Enum) != 1 {
		t.Errorf("%+v", all["kind"])
	}
	in := all["disks"].Nested
	if in["tier"] == nil || len(in["tier"].Enum) != 2 || in["size"] == nil || in["size"].Minimum == nil {
		t.Errorf("%+v", in)
	}
}
