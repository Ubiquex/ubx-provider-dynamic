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

		// Its own, then the nearest part, then the later one.
		"the same property in two parts": {`{
			"Deep": {"properties": {"own": {"type": "integer"}, "near": {"type": "integer"}}},
			"First": {"properties": {"later": {"type": "integer"}, "near": {"type": "string"}}},
			"Second": {"allOf": [{"$ref": "#/components/schemas/Deep"}], "properties": {"later": {"type": "string"}}},
			"Thing": {"allOf": [{"$ref": "#/components/schemas/First"}, {"$ref": "#/components/schemas/Second"}], "properties": {"own": {"type": "string"}}}}`,
			[]string{"later String", "near String", "own String"}},
	} {
		t.Run(name, func(t *testing.T) {
			if got := outline(build(document(t, c.schemas)["Thing"].Value), ""); !slices.Equal(got, c.want) {
				t.Errorf("got\n\t%s\nwant\n\t%s", strings.Join(got, "\n\t"), strings.Join(c.want, "\n\t"))
			}
		})
	}
}
