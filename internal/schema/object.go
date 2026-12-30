package schema

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"
)

// eachProperty calls f for every property that a value of s can have: its own,
// those of the parts that it is put together from (allOf), those of its branches
// (oneOf, anyOf) and those of its kinds (discriminator), however deep they are.
// A property that s has in more than one place comes more than once, and the
// first one counts:
//
//   - its own before that of a part, and that of a part before that of a part of
//     a part
//   - that of a later part before that of an earlier one as deep
//   - that of a part before that of a branch
//   - that of an earlier branch before that of a later one
//
// The last rule loses what only the later branch has inside the property. It
// holds where each branch lists its properties, and types that are in use have
// it. Everything else that has more than one shape was open or missing before,
// so the rule would take something away there: kinds, branches that are put
// together from parts, and whatever is inside one of these (inside is true for
// it). There joined is true, and what each of them has counts. See Object.
func eachProperty(s *openapi3.Schema, inside bool, f func(name string, p *openapi3.SchemaRef, joined bool)) {
	seen := map[*openapi3.Schema]bool{}
	// A schema can have itself among the parts of its branches: the kinds of a
	// thing say that they are the thing, and the thing lists them.
	var walk func(s *openapi3.Schema, joined bool)
	walk = func(s *openapi3.Schema, joined bool) {
		var parts []*openapi3.Schema
		for level := []*openapi3.Schema{s}; len(level) > 0; {
			var deeper []*openapi3.Schema
			for _, part := range level {
				if part == nil || seen[part] {
					continue
				}
				seen[part] = true
				for _, name := range slices.Sorted(maps.Keys(part.Properties)) {
					f(name, part.Properties[name], joined)
				}
				for _, p := range slices.Backward(part.AllOf) {
					deeper = append(deeper, p.Value)
				}
				parts = append(parts, part)
			}
			level = deeper
		}
		for _, part := range parts {
			for _, branches := range []openapi3.SchemaRefs{part.OneOf, part.AnyOf} {
				if !isObjectRef(&openapi3.SchemaRef{Value: s}) && !all(branches, isObjectRef) {
					continue // a value can also be something that has no properties
				}
				for _, b := range branches {
					walk(b.Value, joined || inside || !all(branches, listsAll))
				}
			}
		}
		// A kind says that it has everything of its base. The other kinds of the
		// base aren't meant then, so only s itself counts here.
		if len(parts) > 0 && s.Discriminator != nil {
			for _, name := range slices.Sorted(maps.Keys(s.Discriminator.Mapping)) {
				walk(s.Discriminator.Mapping[name].Value, true)
			}
		}
	}
	walk(s, false)
}

// listsAll says whether an object lists all of its properties itself.
func listsAll(b *openapi3.SchemaRef) bool {
	return b.Value != nil && isObjectType(b.Value) && len(b.Value.AllOf) == 0
}

// https://github.com/Azure/autorest/blob/main/docs/extensions/readme.md#x-ms-discriminator-value
const discriminatorValue = "x-ms-discriminator-value"

const inDocument = "#/components/schemas/"

// FindKinds gives every schema with a discriminator the kinds that it has. In
// OpenAPI 3 a mapping lists them. In Swagger 2 nothing does: each kind has the
// schema in its allOf, and only the document as a whole says which they are.
// https://swagger.io/specification/v2/#composition-and-inheritance-polymorphism
//
// The value of the discriminator is the name of the kind, or what Azure has for
// it beside the name.
func FindKinds(doc *openapi3.T) {
	if doc == nil || doc.Components == nil {
		return
	}
	under := map[*openapi3.Schema][]string{}
	for _, name := range slices.Sorted(maps.Keys(doc.Components.Schemas)) {
		if s := doc.Components.Schemas[name].Value; s != nil {
			for _, part := range s.AllOf {
				under[part.Value] = append(under[part.Value], name)
			}
		}
	}
	for _, ref := range doc.Components.Schemas {
		s := ref.Value
		if s == nil || s.Discriminator == nil || len(s.OneOf)+len(s.AnyOf) > 0 {
			continue // the branches are the kinds
		}
		if mapping := s.Discriminator.Mapping; len(mapping) > 0 {
			for value, kind := range mapping { // the loader leaves these alone
				if of := doc.Components.Schemas[strings.TrimPrefix(kind.Ref, inDocument)]; kind.Value == nil && of != nil {
					mapping[value] = openapi3.MappingRef{Ref: kind.Ref, Value: of.Value}
				}
			}
			continue
		}
		if len(under[s]) == 0 {
			continue
		}
		kinds, had := map[string]openapi3.MappingRef{}, map[string]bool{}
		for next := slices.Clone(under[s]); len(next) > 0; next = next[1:] {
			name := next[0]
			kind := doc.Components.Schemas[name].Value
			if had[name] || kind == s {
				continue
			}
			had[name] = true
			value, _ := kind.Extensions[discriminatorValue].(string)
			if _, taken := kinds[value]; value == "" || taken {
				value = name
			}
			kinds[value] = openapi3.MappingRef{Ref: inDocument + name, Value: kind}
			next = append(next, under[kind]...)
		}
		s.Discriminator.Mapping = kinds
	}
}

// required are the properties that every value of s has to have. A branch or a
// kind can't say that.
func required(s *openapi3.Schema) map[string]bool {
	out, seen := map[string]bool{}, map[*openapi3.Schema]bool{}
	var walk func(s *openapi3.Schema)
	walk = func(s *openapi3.Schema) {
		if s == nil || seen[s] {
			return
		}
		seen[s] = true
		for _, name := range s.Required {
			out[name] = true
		}
		for _, part := range s.AllOf {
			walk(part.Value)
		}
	}
	walk(s)
	return out
}

// Object is s as one object with all of its properties, or nil if it has none
// that are known.
//
// The kinds of a thing often use one name for different things: each linked
// service of a data factory has its own typeProperties. Such a property can be
// what any of the kinds has for it. Joined says that it is such a property, or
// inside one, and that is what inside has to be for a schema that is in it.
func Object(s *openapi3.Schema, inside bool) *openapi3.Schema {
	props, others := openapi3.Schemas{}, map[string]openapi3.SchemaRefs{}
	eachProperty(s, inside, func(name string, p *openapi3.SchemaRef, joined bool) {
		if p == nil || props[name] != nil {
			return
		}
		if joined {
			others[name] = append(others[name], p)
		} else {
			props[name] = p
		}
	})
	for name, of := range others {
		if props[name] == nil {
			props[name] = join(of)
		}
	}
	for name, p := range props {
		if inside || others[name] != nil {
			marked := maps.Clone(p.Extensions)
			if marked == nil {
				marked = map[string]any{}
			}
			marked[joinedMark] = true
			props[name] = &openapi3.SchemaRef{Ref: p.Ref, Value: p.Value, Extensions: marked}
		}
	}
	if len(props) == 0 {
		return nil
	}
	return &openapi3.Schema{Properties: props, Required: slices.Sorted(maps.Keys(required(s)))}
}

const joinedMark = "x-ubx-joined"

// Joined says whether a property that Object found has to be read as inside.
func Joined(p *openapi3.SchemaRef) bool { return p != nil && p.Extensions[joinedMark] != nil }

// join is a schema for what any of these are. Objects become one with the
// properties of all of them, and lists one with the elements of all of them.
func join(refs openapi3.SchemaRefs) *openapi3.SchemaRef {
	var of openapi3.SchemaRefs
	for _, p := range refs {
		if p.Value != nil && !slices.ContainsFunc(of, func(q *openapi3.SchemaRef) bool { return q.Value == p.Value }) {
			of = append(of, p)
		}
	}
	if len(of) == 0 {
		return refs[0]
	}
	if len(of) == 1 {
		return of[0]
	}
	out := &openapi3.Schema{ReadOnly: !slices.ContainsFunc(of, func(p *openapi3.SchemaRef) bool { return !ReadOnly(p) })}
	for _, p := range of {
		out.Description = cmp.Or(out.Description, p.Value.Description)
	}
	isList := func(p *openapi3.SchemaRef) bool {
		said := Said(p.Value)
		return said.Type.Is("array") && said.Items != nil
	}
	switch {
	case all(of, isList):
		var items openapi3.SchemaRefs
		for _, p := range of {
			items = append(items, Said(p.Value).Items)
		}
		out.Type, out.Items = &openapi3.Types{"array"}, join(items)
	case all(of, hasProperties):
		out.Type, out.Discriminator = &openapi3.Types{"object"}, &openapi3.Discriminator{Mapping: map[string]openapi3.MappingRef{}}
		for i, p := range of {
			out.Discriminator.Mapping[fmt.Sprintf("%04d", i)] = openapi3.MappingRef(*p)
		}
	default:
		out.AnyOf = of
	}
	return openapi3.NewSchemaRef("", out)
}

func hasProperties(p *openapi3.SchemaRef) bool {
	found := false
	eachProperty(p.Value, true, func(string, *openapi3.SchemaRef, bool) { found = true })
	return found
}

// Said is the schema that says what a value of s is, for one without
// properties. It is s, unless s only has parts: then it is the last of them that
// says something.
func Said(s *openapi3.Schema) *openapi3.Schema { return said(s, map[*openapi3.Schema]bool{}) }

func said(s *openapi3.Schema, seen map[*openapi3.Schema]bool) *openapi3.Schema {
	if s == nil || seen[s] || len(s.AllOf) == 0 || saysKind(s) {
		return s
	}
	seen[s] = true
	for _, part := range slices.Backward(s.AllOf) {
		if p := said(part.Value, seen); p != nil && saysKind(p) {
			return p
		}
	}
	return s
}

// saysKind says whether s itself has more of a value than that it is an object.
func saysKind(s *openapi3.Schema) bool {
	return len(s.OneOf) > 0 || len(s.AnyOf) > 0 || s.AdditionalProperties.Schema != nil || s.Type != nil && !s.Type.Is("object")
}

// isObject says whether every value of s is an object. A schema that is only
// put together from others has no type of its own.
func isObject(s *openapi3.Schema, seen map[*openapi3.Schema]bool) bool {
	if s == nil || seen[s] {
		return false
	}
	if isObjectType(s) {
		return true
	}
	seen[s] = true
	defer delete(seen, s)
	is := func(b *openapi3.SchemaRef) bool { return isObject(b.Value, seen) }
	return slices.ContainsFunc(s.AllOf, is) || all(s.OneOf, is) || all(s.AnyOf, is)
}

func all(branches openapi3.SchemaRefs, is func(*openapi3.SchemaRef) bool) bool {
	return len(branches) > 0 && !slices.ContainsFunc(branches, func(b *openapi3.SchemaRef) bool { return !is(b) })
}

func isObjectRef(b *openapi3.SchemaRef) bool { return isObject(b.Value, map[*openapi3.Schema]bool{}) }
