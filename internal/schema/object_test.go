package schema

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// document has the schemas of a spec, and the kinds that they have.
func document(t *testing.T, schemas string) openapi3.Schemas {
	t.Helper()
	doc, err := openapi3.NewLoader().LoadFromData([]byte(`{"openapi": "3.0.0", "info": {"title": "x", "version": "1"}, "paths": {}, "components": {"schemas": ` + schemas + `}}`))
	if err != nil {
		t.Fatal(err)
	}
	FindKinds(doc)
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

		"the same property in two branches": {`{
			"Thing": {"properties": {"either": {"oneOf": [{"properties": {"a": {"type": "integer"}, "x": {"properties": {"p": {"type": "string"}}}}}, {"properties": {"a": {"type": "string"}, "x": {"properties": {"q": {"type": "string"}}}}}]}}}}`,
			[]string{"either.a DynamicPseudoType", "either.x.p String", "either.x.q String"}},

		// Its own, then the nearest part, then the later one.
		"the same property in two parts": {`{
			"Deep": {"properties": {"own": {"type": "integer"}, "near": {"type": "integer"}}},
			"First": {"properties": {"later": {"type": "integer"}, "near": {"type": "string"}}},
			"Second": {"allOf": [{"$ref": "#/components/schemas/Deep"}], "properties": {"later": {"type": "string"}}},
			"Thing": {"allOf": [{"$ref": "#/components/schemas/First"}, {"$ref": "#/components/schemas/Second"}], "properties": {"own": {"type": "string"}}}}`,
			[]string{"later String", "near String", "own String"}},

		// All parts hold at once. The result of Cloudflare is a list in one part,
		// and in a later one anything.
		"objects and lists in two parts": {`{
			"Common": {"properties": {"result": {"anyOf": [{"type": "object"}, {"type": "array", "items": {"type": "object"}}]}, "more": {"type": "object"}, "size": {"type": "integer"}}},
			"Thing": {"allOf": [
				{"properties": {"result": {"properties": {"a": {"type": "string"}}}, "more": {"properties": {"b": {"type": "string"}}}, "size": {"properties": {"c": {"type": "string"}}}, "list": {"type": "array", "items": {"properties": {"d": {"type": "string"}}}}}},
				{"properties": {"more": {"properties": {"e": {"type": "string"}}}, "list": {"type": "array", "items": {"properties": {"f": {"type": "string"}}}}}},
				{"$ref": "#/components/schemas/Common"}]}}`,
			[]string{"list[].d String", "list[].f String", "more.b String", "more.e String", "result.a String", "size Number"}},

		// Each group is another kind of condition, and has conditions.
		"branches that are inside themselves": {`{
			"Group": {"properties": {"conditions": {"type": "array", "items": {"$ref": "#/components/schemas/Condition"}}, "kind": {"type": "string"}}},
			"Single": {"properties": {"conditions": {"type": "array", "items": {"properties": {"value": {"type": "string"}}}}}},
			"Condition": {"oneOf": [{"$ref": "#/components/schemas/Single"}, {"$ref": "#/components/schemas/Group"}]},
			"Thing": {"properties": {"condition": {"$ref": "#/components/schemas/Condition"}}}}`,
			[]string{"condition.conditions[].conditions DynamicPseudoType", "condition.conditions[].kind String", "condition.conditions[].value String", "condition.kind String"}},

		// A list can't have elements of two types, and these can be a text and a
		// number. So it is open as a whole.
		"lists and maps of anything": {`{
			"Thing": {"properties": {
				"any": {"type": "array", "items": {}}, "unsaid": {"type": "array"}, "map": {"type": "object", "additionalProperties": {"oneOf": [{"type": "string"}, {"type": "integer"}]}},
				"deep": {"type": "array", "items": {"type": "array", "items": {"type": "object"}}}, "texts": {"type": "object", "additionalProperties": {"type": "string"}},
				"in": {"type": "array", "items": {"properties": {"any": {}, "all": {"type": "array", "items": {}}}}}}}}`,
			[]string{"any DynamicPseudoType", "deep DynamicPseudoType", "in[].all DynamicPseudoType", "in[].any DynamicPseudoType", "map DynamicPseudoType", "texts{} String", "unsaid DynamicPseudoType"}},

		"the kinds of a thing": {`{
			"Link": {"type": "object", "discriminator": {"propertyName": "kind"}, "required": ["kind"], "properties": {"kind": {"type": "string"}}},
			"Web": {"allOf": [{"$ref": "#/components/schemas/Link"}], "required": ["more"], "properties": {"more": {"required": ["url"], "properties": {"url": {"type": "string"}}}, "open": {"type": "string"}}},
			"SafeWeb": {"allOf": [{"$ref": "#/components/schemas/Web"}], "properties": {"cert": {"type": "string"}}},
			"File": {"allOf": [{"$ref": "#/components/schemas/Link"}], "properties": {"more": {"properties": {"path": {"type": "string"}}}, "open": {"type": "boolean"}}},
			"Thing": {"properties": {"links": {"type": "array", "items": {"$ref": "#/components/schemas/Link"}}, "file": {"$ref": "#/components/schemas/File"}}}}`,
			[]string{
				"file.kind String", "file.more.path String", "file.open Bool", // nothing of the other kinds
				"links[].cert String", "links[].kind String", "links[].more.path String", "links[].more.url String", "links[].open DynamicPseudoType"}},

		"branches inside of kinds": {`{
			"Link": {"type": "object", "discriminator": {"propertyName": "kind"}, "properties": {"kind": {"type": "string"}}},
			"Web": {"allOf": [{"$ref": "#/components/schemas/Link"}], "properties": {"any": {"type": "array", "items": {"$ref": "#/components/schemas/Either"}}, "in": {"properties": {"either": {"$ref": "#/components/schemas/Either"}}}}},
			"File": {"allOf": [{"$ref": "#/components/schemas/Link"}], "properties": {"any": {"type": "array", "items": {"properties": {"r": {"type": "string"}}}}}},
			"Either": {"oneOf": [{"properties": {"x": {"properties": {"p": {"type": "string"}}}}}, {"properties": {"x": {"properties": {"q": {"type": "string"}}}}}]},
			"Thing": {"properties": {"a": {"$ref": "#/components/schemas/Link"}, "b": {"$ref": "#/components/schemas/Either"}}}}`,
			[]string{"a.any[].r String", "a.any[].x.p String", "a.any[].x.q String", "a.in.either.x.p String", "a.in.either.x.q String", "a.kind String", "b.x.p String", "b.x.q String"}},

		// An object without properties says nothing of what is in it.
		"a list that is inside itself": {`{
			"Group": {"properties": {"name": {"type": "string"}, "groups": {"type": "array", "items": {"$ref": "#/components/schemas/Group"}}}},
			"Thing": {"properties": {"groups": {"type": "array", "items": {"$ref": "#/components/schemas/Group"}}}}}`,
			[]string{"groups[].groups DynamicPseudoType", "groups[].name String"}},

		"a list in a list that is inside itself": {`{
			"Group": {"properties": {"name": {"type": "string"}, "groups": {"type": "array", "items": {"type": "array", "items": {"$ref": "#/components/schemas/Group"}}}}},
			"Thing": {"properties": {"group": {"$ref": "#/components/schemas/Group"}}}}`,
			[]string{"group.groups DynamicPseudoType", "group.name String"}},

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

func TestFindKinds(t *testing.T) {
	s := document(t, `{
		"Link": {"discriminator": {"propertyName": "kind"}, "properties": {"kind": {"type": "string"}}},
		"Web": {"x-ms-discriminator-value": "Http", "allOf": [{"$ref": "#/components/schemas/Link"}]},
		"SafeWeb": {"allOf": [{"$ref": "#/components/schemas/Web"}]},
		"Listed": {"discriminator": {"propertyName": "kind", "mapping": {"one": "#/components/schemas/One"}}},
		"One": {"allOf": [{"$ref": "#/components/schemas/Listed"}]},
		"Two": {"allOf": [{"$ref": "#/components/schemas/Listed"}]}}`)
	kinds := s["Link"].Value.Discriminator.Mapping
	if len(kinds) != 2 || kinds["Http"].Value != s["Web"].Value || kinds["SafeWeb"].Value != s["SafeWeb"].Value {
		t.Errorf("the kinds of Link are %v", kinds)
	}
	// A spec that lists the kinds knows best.
	if kinds := s["Listed"].Value.Discriminator.Mapping; len(kinds) != 1 || kinds["one"].Value != s["One"].Value {
		t.Errorf("the kinds of Listed are %v", kinds)
	}
	FindKinds(nil)
}

func TestSettable(t *testing.T) {
	s := document(t, `{
		"Card": {"properties": {"name": {"type": "string"}, "guid": {"type": "string", "readOnly": true}, "address": {"$ref": "#/components/schemas/Address"}}},
		"Address": {"properties": {"ip": {"type": "string"}, "etag": {"type": "string", "readOnly": true}, "card": {"$ref": "#/components/schemas/Card"}, "by": {"properties": {"who": {"type": "string", "readOnly": true}}}}},
		"Rule": {"discriminator": {"propertyName": "kind"}, "properties": {"kind": {"type": "string"}}},
		"Fusion": {"allOf": [{"$ref": "#/components/schemas/Rule"}], "properties": {"level": {"type": "string", "readOnly": true}}},
		"Planned": {"allOf": [{"$ref": "#/components/schemas/Rule"}], "properties": {"level": {"type": "string"}}},
		"Thing": {"properties": {
			"address": {"$ref": "#/components/schemas/Address"},
			"rules": {"type": "array", "items": {"$ref": "#/components/schemas/Rule"}},
			"by": {"type": "object", "additionalProperties": {"$ref": "#/components/schemas/Address"}},
			"tags": {"type": "object"}}}}`)["Thing"].Value
	var is any
	if err := json.Unmarshal([]byte(`{
		"address": {"ip": "1", "etag": "x", "by": {"who": "me"}, "card": {"name": "n", "guid": "x", "address": {"ip": "2", "etag": "x"}}},
		"rules": [{"kind": "Fusion", "level": "High"}, {"kind": "Planned", "level": "Low"}, {"kind": "New", "level": "Low"}],
		"by": {"a": {"etag": "x", "ip": "3"}},
		"tags": {"etag": "mine"}, "unknown": {"etag": "kept"}}`), &is); err != nil {
		t.Fatal(err)
	}
	got, _ := json.Marshal(Settable(is, s))
	want := `{"address":{"card":{"address":{"ip":"2"},"name":"n"},"ip":"1"},"by":{"a":{"ip":"3"}},"rules":[{"kind":"Fusion"},{"kind":"Planned","level":"Low"},{"kind":"New","level":"Low"}],"tags":{"etag":"mine"},"unknown":{"etag":"kept"}}`
	if string(got) != want {
		t.Errorf("got  %s\nwant %s", got, want)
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

// A certificate of Azure is one of several kinds, and only one of them has a
// secretSource that the API sets. It says so beside its reference.
func TestAMarkOfOneKindIsNotOneOfAll(t *testing.T) {
	for name, order := range map[string]string{"first": `{"$ref": "#/components/schemas/Managed"}, {"$ref": "#/components/schemas/Own"}`, "last": `{"$ref": "#/components/schemas/Own"}, {"$ref": "#/components/schemas/Managed"}`} {
		s := document(t, `{
		 "Source": {"type": "object", "properties": {"id": {"type": "string"}}},
		 "Managed": {"type": "object", "properties": {"source": {"$ref": "#/components/schemas/Source", "x-ms-mutability": ["read"]}, "state": {"type": "string", "readOnly": true}}},
		 "Own": {"type": "object", "properties": {"source": {"$ref": "#/components/schemas/Source"}}},
		 "Thing": {"type": "object", "properties": {"certificate": {"oneOf": [`+order+`]}}}}`)
		for _, a := range NewTranslator().BuildTopLevel(s["Thing"].Value, "thing") {
			if a.NestedType == nil {
				t.Fatalf("%s: the certificate is a %v", name, a.Type)
			}
			for _, in := range a.NestedType.Attributes {
				if in.Name == "source" && !in.Optional {
					t.Errorf("%s: nobody can set the source", name)
				}
				if in.Name == "state" && in.Optional {
					t.Errorf("%s: a user can set the state", name)
				}
			}
		}
	}
}
