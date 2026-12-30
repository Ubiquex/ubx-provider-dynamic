package standin

import (
	"fmt"
	"strings"
	"testing"
)

// Each way that a spec can have a property, in one type.
func TestProperties(t *testing.T) {
	spec, err := Read([]byte(`{"openapi": "3.0.0", "paths": {
		"/things": {"post": {"requestBody": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/Thing"}}}}, "responses": {}}},
		"/things/{id}": {
			"get": {"responses": {"200": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/Thing"}}}}}},
			"patch": {"requestBody": {"content": {"application/json": {"schema": {"properties": {"later": {"type": "string"}, "own": {"type": "string"}}}}}}, "responses": {}}}},
		"components": {"schemas": {
			"Base": {"properties": {"id": {"type": "string"}}},
			"Middle": {"allOf": [{"$ref": "#/components/schemas/Base"}], "properties": {"tags": {"additionalProperties": {"type": "string"}}}},
			"Thing": {"allOf": [{"$ref": "#/components/schemas/Middle"}], "properties": {
				"own": {"type": "string"},
				"either": {"oneOf": [{"properties": {"a": {"type": "integer"}}}, {"properties": {"a": {"type": "string"}, "b": {"type": "boolean"}}}]},
				"links": {"type": "array", "items": {"$ref": "#/components/schemas/Link"}},
				"again": {"$ref": "#/components/schemas/Thing"}}},
			"Link": {"discriminator": {"propertyName": "kind"}, "properties": {"kind": {"type": "string"}}},
			"Web": {"allOf": [{"$ref": "#/components/schemas/Link"}], "properties": {"url": {"type": "string"}}},
			"SafeWeb": {"allOf": [{"$ref": "#/components/schemas/Web"}], "properties": {"cert": {"type": "string"}}}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	s := New(spec)
	all, err := s.Properties("POST", "/things", "/things/{id}")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	var walk func(p Property, above []string)
	walk = func(p Property, above []string) {
		in, above := s.Inside(p, above)
		for _, q := range in {
			if q.Name != "" {
				got = append(got, oneSpace(fmt.Sprintf("%s %s %s%s%s", q.Path, q.Way, q.Kind, map[bool]string{true: " twice"}[q.Twice], map[bool]string{true: " change"}[q.OnlyInChange])))
			}
			walk(q, above)
		}
	}
	walk(all, nil)
	want := `again own object
either own object
either.a union twice
either.b union boolean
id nested string
later own string change
links own array
links[].cert kind string
links[].kind own string
links[].url kind string
own own string
tags allOf map`
	if g := strings.Join(got, "\n"); g != want {
		t.Errorf("got\n%s\nwant\n%s", g, want)
	}
}

func oneSpace(s string) string { return strings.Join(strings.Fields(s), " ") }

// A kind has what its base has, and not what the other kinds have.
func TestOneKind(t *testing.T) {
	spec, err := Read([]byte(`{"openapi": "3.0.0", "paths": {}, "components": {"schemas": {
		"Link": {"discriminator": {"propertyName": "kind"}, "properties": {"kind": {"type": "string"}}},
		"Web": {"allOf": [{"$ref": "#/components/schemas/Link"}], "properties": {"url": {"type": "string"}}},
		"File": {"allOf": [{"$ref": "#/components/schemas/Link"}], "properties": {"path": {"type": "string"}}}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	in, _ := spec.parts(map[string]any{"$ref": "#/components/schemas/Web"})
	for _, p := range in {
		got = append(got, p.name)
	}
	if g := strings.Join(got, " "); g != "url kind" {
		t.Errorf("a Web has %s", g)
	}
}
