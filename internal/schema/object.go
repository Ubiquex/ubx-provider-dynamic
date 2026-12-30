package schema

import (
	"maps"
	"slices"

	"github.com/getkin/kin-openapi/openapi3"
)

// eachProperty calls f for every property that a value of s can have: its own,
// those of the parts that it is put together from (allOf) and those of its
// branches (oneOf, anyOf), however deep they are.
// A property that s has in more than one place comes more than once, and the
// first one counts:
//
//   - its own before that of a part, and that of a part before that of a part of
//     a part
//   - that of a later part before that of an earlier one as deep
//   - that of a part before that of a branch
//   - that of an earlier branch before that of a later one
//
// The last rule loses what only the later branch has inside the property. And a
// branch that is itself put together from parts has nothing here.
func eachProperty(s *openapi3.Schema, f func(name string, p *openapi3.SchemaRef)) {
	seen := map[*openapi3.Schema]bool{}
	// A schema can have itself among the parts of its branches.
	var walk func(s *openapi3.Schema)
	walk = func(s *openapi3.Schema) {
		var parts []*openapi3.Schema
		for level := []*openapi3.Schema{s}; len(level) > 0; {
			var deeper []*openapi3.Schema
			for _, part := range level {
				if part == nil || seen[part] {
					continue
				}
				seen[part] = true
				for _, name := range slices.Sorted(maps.Keys(part.Properties)) {
					f(name, part.Properties[name])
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
				if !all(branches, listsAll) {
					continue
				}
				for _, b := range branches {
					walk(b.Value)
				}
			}
		}
	}
	walk(s)
}

// listsAll says whether an object lists all of its properties itself.
func listsAll(b *openapi3.SchemaRef) bool {
	return b.Value != nil && isObjectType(b.Value) && len(b.Value.AllOf) == 0
}

// required are the properties that every value of s has to have. A branch
// can't say that.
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
func Object(s *openapi3.Schema) *openapi3.Schema {
	props := openapi3.Schemas{}
	eachProperty(s, func(name string, p *openapi3.SchemaRef) {
		if p != nil && props[name] == nil {
			props[name] = p
		}
	})
	if len(props) == 0 {
		return nil
	}
	return &openapi3.Schema{Properties: props, Required: slices.Sorted(maps.Keys(required(s)))}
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

func all(branches openapi3.SchemaRefs, is func(*openapi3.SchemaRef) bool) bool {
	return len(branches) > 0 && !slices.ContainsFunc(branches, func(b *openapi3.SchemaRef) bool { return !is(b) })
}
