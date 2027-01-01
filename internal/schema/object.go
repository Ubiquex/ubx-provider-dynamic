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
//
// A property that s has in more than one place comes more than once. Its own is
// the first, then that of a part before that of a part of a part, and that of a
// later part before that of an earlier one. All of these hold for every value.
// What a branch or a kind has is only for some, and joined says so.
func eachProperty(s *openapi3.Schema, f func(name string, p *openapi3.SchemaRef, joined bool)) {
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
					walk(b.Value, true)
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
// The branches and the kinds of a thing often use one name for different things:
// each linked service of a data factory has its own typeProperties. Such a
// property can be what any of them has for it.
func Object(s *openapi3.Schema) *openapi3.Schema {
	hold, can := map[string]openapi3.SchemaRefs{}, map[string]openapi3.SchemaRefs{}
	eachProperty(s, func(name string, p *openapi3.SchemaRef, joined bool) {
		if p == nil {
			return
		}
		if joined {
			can[name] = append(can[name], p)
		} else {
			hold[name] = append(hold[name], p)
		}
	})
	props := openapi3.Schemas{}
	for name, of := range can {
		hold[name] = append(hold[name], join(of))
	}
	for name, of := range hold {
		props[name] = both(of)
	}
	if len(props) == 0 {
		return nil
	}
	return &openapi3.Schema{Properties: props, Required: slices.Sorted(maps.Keys(required(s)))}
}

// PropertyNames are the names of the properties of o, sorted, and of two that are
// one attribute the one that somebody can set first. Azure's Slack channel has an
// IsValidated that only the server sets, and its Kik channel an isValidated that
// people do.
func PropertyNames(o *openapi3.Schema) []string {
	names, first := slices.Sorted(maps.Keys(o.Properties)), map[string]int{}
	for j, name := range names {
		i, had := first[ToSnakeCase(name)]
		if !had {
			first[ToSnakeCase(name)] = j
		} else if p, q := o.Properties[names[i]], o.Properties[name]; (p == nil || ReadOnly(p)) && q != nil && !ReadOnly(q) {
			names[i], names[j] = name, names[i]
		}
	}
	return names
}

// both is a schema for what is all of these at the same time. The first one
// counts. Objects have the properties of all of them, and so have the elements
// of lists: a later part can say no more of a result than that there is one.
func both(refs openapi3.SchemaRefs) *openapi3.SchemaRef { return stillSecret(wholeOf(refs), refs) }

func wholeOf(refs openapi3.SchemaRefs) *openapi3.SchemaRef {
	of := different(refs)
	i := slices.IndexFunc(of, func(p *openapi3.SchemaRef) bool { return isList(p) || hasProperties(p) || isPlain(Said(p.Value)) })
	if i < 0 { // and an object or a list of some, which the result of Cloudflare can be, says less than that
		i = slices.IndexFunc(of, func(p *openapi3.SchemaRef) bool { return saysKind(Said(p.Value)) })
	}
	if len(of) < 2 || i < 0 {
		return refs[0]
	}
	var more openapi3.SchemaRefs
	switch {
	case hasProperties(of[i]):
		for _, p := range of[i:] {
			if hasProperties(p) {
				more = append(more, p)
			}
		}
	case isList(of[i]):
		var items openapi3.SchemaRefs
		for _, p := range of[i:] {
			if isList(p) {
				items = append(items, Said(p.Value).Items)
			}
		}
		if len(items) > 1 {
			more = openapi3.SchemaRefs{openapi3.NewSchemaRef("", &openapi3.Schema{Type: &openapi3.Types{"array"}, Items: both(items)})}
		}
	}
	if i == 0 && (len(more) == 0 || len(more) == 1 && more[0] == of[0]) {
		return of[0]
	}
	if len(more) == 0 {
		more = openapi3.SchemaRefs{of[i]}
	}
	first := of[0].Value
	whole := &openapi3.Schema{Description: first.Description, ReadOnly: first.ReadOnly, WriteOnly: first.WriteOnly, Nullable: first.Nullable, Deprecated: first.Deprecated, Extensions: from(of[i:], first.Extensions)}
	for _, p := range slices.Backward(more) {
		whole.AllOf = append(whole.AllOf, &openapi3.SchemaRef{Value: p.Value})
	}
	return &openapi3.SchemaRef{Value: whole, Extensions: of[0].Extensions}
}

// stillSecret is p, which was made from these. It is a secret if one of them is: the
// credentials of a connection in Azure are one only for the kind with keys of its own.
func stillSecret(p *openapi3.SchemaRef, refs openapi3.SchemaRefs) *openapi3.SchemaRef {
	if len(refs) < 2 || !slices.ContainsFunc(refs, Secret) || Secret(p) {
		return p
	}
	out := *p
	if out.Extensions = maps.Clone(p.Extensions); out.Extensions == nil {
		out.Extensions = map[string]any{}
	}
	out.Extensions[oneIsSecret] = true
	return &out
}

const oneIsSecret = "x-ubx-secret"

// madeOf has the schemas that both and join have made one from. Each use of a
// property makes a new one, so where something is inside itself only this shows
// that it is the same again.
const madeOf = "x-ubx-made-of"

func from(refs openapi3.SchemaRefs, had map[string]any) map[string]any {
	out, of := maps.Clone(had), []*openapi3.Schema{}
	for _, p := range refs {
		of = append(of, p.Value)
	}
	if out == nil {
		out = map[string]any{}
	}
	out[madeOf] = of
	return out
}

func sameSchema(a, b *openapi3.Schema) bool {
	if a == b {
		return true
	}
	x, _ := a.Extensions[madeOf].([]*openapi3.Schema)
	y, _ := b.Extensions[madeOf].([]*openapi3.Schema)
	return len(x) > 0 && slices.EqualFunc(x, y, sameSchema)
}

// different are the schemas among these, each one once.
func different(refs openapi3.SchemaRefs) (of openapi3.SchemaRefs) {
	for _, p := range refs {
		if p.Value != nil && !slices.ContainsFunc(of, func(q *openapi3.SchemaRef) bool { return q.Value == p.Value }) {
			of = append(of, p)
		}
	}
	return of
}

// isPlain says whether a value is one of the kinds that have nothing in them.
func isPlain(s *openapi3.Schema) bool {
	if branches := slices.Concat(s.OneOf, s.AnyOf); len(branches) > 0 {
		return all(branches, func(b *openapi3.SchemaRef) bool { return b.Value != nil && isPlain(Said(b.Value)) })
	}
	return s.Type.Is("string") || s.Type.Is("number") || s.Type.Is("integer") || s.Type.Is("boolean")
}

func isList(p *openapi3.SchemaRef) bool {
	said := Said(p.Value)
	return said.Type.Is("array") && said.Items != nil
}

// join is a schema for what any of these are. Objects become one with the
// properties of all of them, and lists one with the elements of all of them.
func join(refs openapi3.SchemaRefs) *openapi3.SchemaRef { return stillSecret(anyOf(refs), refs) }

func anyOf(refs openapi3.SchemaRefs) *openapi3.SchemaRef {
	// One of them can have a mark beside its reference, as the secretSource of a
	// managed certificate in Azure, which only the API sets. A user can still set
	// it in the others, so the one with the fewest marks counts.
	marks := func(p *openapi3.SchemaRef) int {
		switch {
		case ReadOnly(p):
			return 2
		case Fixed(p) || Hidden(p):
			return 1
		}
		return 0
	}
	of := different(refs)
	for i := range of {
		for _, p := range refs {
			if p.Value == of[i].Value && marks(p) < marks(of[i]) {
				of[i] = p
			}
		}
	}
	if len(of) == 0 {
		return refs[0]
	}
	if len(of) == 1 {
		return of[0]
	}
	out := &openapi3.Schema{Extensions: from(of, nil), ReadOnly: !slices.ContainsFunc(of, func(p *openapi3.SchemaRef) bool { return !ReadOnly(p) })}
	for _, p := range of {
		out.Description = cmp.Or(out.Description, p.Value.Description)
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
	eachProperty(p.Value, func(string, *openapi3.SchemaRef, bool) { found = true })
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
