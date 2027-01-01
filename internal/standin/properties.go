package standin

import (
	"fmt"
	"slices"
	"strings"
)

// Way is how a spec has a property of an object. It is what a reader of the
// spec has to follow to find it.
type Way string

const (
	Own    Way = "own"    // the schema lists it
	Part   Way = "allOf"  // one of its parts does
	Nested Way = "nested" // a part of a part does
	Union  Way = "union"  // it is in one of a oneOf or an anyOf
	OfKind Way = "kind"   // the schema has a discriminator, and one of the kinds of it has the property
)

var ways = []Way{Own, Part, Nested, Union, OfKind}

// Property is one property in the requests and the answers of a type, or the
// elements of an array or a map.
type Property struct {
	Path string // properties.subnets[].name
	Name string // the last part of it, empty for elements
	// Kind is what a value is: object, array, map, string, number, boolean, or
	// empty if the spec leaves it open or has more than one.
	Kind string
	// Way is the simplest way to the property, and Twice that one schema has it
	// in more than one place. OnlyInChange is that neither the create nor the
	// answer has it.
	Way                 Way
	Twice, OnlyInChange bool
	// Secret is that one of the schemas calls a value a secret, and Listed that they all
	// list the values that it can have.
	Secret, Listed bool

	schemas []source
}

// source is a schema for a value, and the operation that it is from.
type source struct {
	schema any
	change bool
}

// Properties are the bodies and the answer that make up a type, as one object:
// the body of the create, those of the operations that change it, and the
// thing in the answer to a read. What is around the thing isn't a part of it.
func (s *Standin) Properties(method, create, read string) (Property, error) {
	return s.spec.properties(method, create, read)
}

func (s *Spec) properties(method, create, read string) (Property, error) {
	out := Property{Kind: "object", Way: Own}
	if s.guardOf(read) != nil {
		return out, nil // a member isn't made of the properties of the policy
	}
	if s.bare {
		r := s.resourceAt(read)
		if r == nil {
			return out, fmt.Errorf("the document has nothing that is created and read at %s", read)
		}
		out.schemas = []source{{r.takes, false}, {r.get.answer, false}}
		return out, nil
	}
	from, item := s.route(create), s.route(read)
	if from == nil || from.ops[method] == nil || item == nil || item.ops["GET"] == nil {
		return out, fmt.Errorf("the spec has no %s %s that is read at %s", method, create, read)
	}
	body := s.bodyOf(from.ops[method])
	out.schemas = []source{{body, false}, {s.thingIn(item.ops["GET"], s.place(item.ops["GET"].answer, body)), false}}
	for _, change := range []string{"PATCH", "PUT"} {
		out.schemas = append(out.schemas, source{s.bodyOf(item.ops[change]), true})
	}
	return out, nil
}

// Properties are those of the one schema that a type of CloudFormation has.
func (t *Controlled) Properties(string, string, string) (Property, error) {
	return Property{Kind: "object", Way: Own, schemas: []source{{t.schema, false}}}, nil
}

// Inside are the properties of an object, by name, and for an array or a map
// one for its elements. above are the schemas that p is inside of. One that is
// in it again has no inside: it would go on for good.
func (s *Standin) Inside(p Property, above []string) (in []Property, refs []string) {
	return s.spec.inside(p, above)
}

func (s *Spec) inside(p Property, above []string) (in []Property, refs []string) {
	byName := map[string]*Property{}
	refs = slices.Clone(above)
	var elements []source
	for _, from := range p.schemas {
		ref := refOf(from.schema)
		if ref != "" && slices.Contains(above, ref) {
			continue
		}
		if ref != "" && !slices.Contains(refs, ref) {
			refs = append(refs, ref)
		}
		in, el := s.parts(from.schema)
		for _, e := range el {
			elements = append(elements, source{e, from.change})
		}
		seen := map[string]bool{}
		for _, one := range in {
			q := byName[one.name]
			if q == nil {
				q = &Property{Name: one.name, Path: strings.TrimPrefix(p.Path+"."+one.name, "."), Way: one.way, OnlyInChange: true}
				byName[one.name] = q
			}
			q.Twice = q.Twice || seen[one.name]
			seen[one.name] = true
			if q.OnlyInChange && !from.change || from.change == q.OnlyInChange && one.way.before(q.Way) {
				q.Way = one.way
			}
			q.OnlyInChange = q.OnlyInChange && from.change
			q.schemas = append(q.schemas, source{one.schema, from.change})
		}
	}
	for _, name := range sortedKeys(byName) {
		q := byName[name]
		q.Kind, q.Secret, q.Listed = s.kindOf(q.schemas), s.secret(q.schemas), s.listed(q.schemas)
		in = append(in, *q)
	}
	if len(in) == 0 && len(elements) > 0 {
		q := Property{Path: p.Path + "[]", Way: Own, schemas: elements}
		if p.Kind == "map" {
			q.Path = p.Path + "{}"
		}
		q.Kind, q.Secret, q.Listed = s.kindOf(elements), s.secret(elements), s.listed(elements)
		in = append(in, q)
	}
	return in, refs
}

// refOf is the reference that a schema is, or the only thing that it has.
func refOf(v any) string {
	m := asMap(v)
	if parts := list(m["allOf"]); len(parts) == 1 && m["properties"] == nil {
		return refOf(parts[0])
	}
	return text(m["$ref"])
}

type part struct {
	name   string
	way    Way
	schema any
}

// parts are all properties that a value of a schema can have, each as often as
// the schema has it, and the schemas of its elements.
func (s *Spec) parts(v any) (in []part, elements []any) {
	seen := map[string]bool{}
	var walk func(v any, way Way, isPart bool)
	walk = func(v any, way Way, isPart bool) {
		m := asMap(v)
		ref := text(m["$ref"])
		if ref != "" {
			if seen[ref] {
				return
			}
			seen[ref] = true
			m = s.follow(v)
		}
		props := asMap(m["properties"])
		for _, name := range sortedKeys(props) {
			in = append(in, part{name, way, props[name]})
		}
		for _, key := range []string{"items", "additionalProperties"} {
			if e := asMap(m[key]); e != nil {
				elements = append(elements, e)
			}
		}
		if by := asMap(m["patternProperties"]); len(by) > 0 {
			elements = append(elements, by[sortedKeys(by)[0]])
		}
		// A kind says that it has everything of its base. The other kinds of the
		// base aren't meant then.
		if ref != "" && !isPart {
			for _, kind := range s.kinds()[ref] {
				walk(map[string]any{"$ref": kind.ref}, OfKind, false)
			}
		}
		for _, b := range append(slices.Clone(list(m["oneOf"])), list(m["anyOf"])...) {
			if way.before(Union) {
				walk(b, Union, false)
			} else {
				walk(b, way, false)
			}
		}
		for _, b := range list(m["allOf"]) {
			switch way {
			case Own:
				walk(b, Part, true)
			case Part:
				walk(b, Nested, true)
			default:
				walk(b, way, true)
			}
		}
	}
	walk(v, Own, false)
	return in, elements
}

// before says whether a is a simpler way than b.
func (a Way) before(b Way) bool { return slices.Index(ways, a) < slices.Index(ways, b) }

// aKind is a schema that says it is a kind of another one, and the value that
// the discriminator has for it.
type aKind struct{ ref, value string }

// kinds are the kinds of each schema with a discriminator, by reference. A
// mapping can list them. In Swagger 2 the base only has a discriminator, and
// each kind has the base in its allOf. The value is the name of the kind, unless
// it has another one:
// https://swagger.io/specification/v2/#composition-and-inheritance-polymorphism
// https://github.com/Azure/autorest/blob/main/docs/extensions/readme.md#x-ms-discriminator-value
func (s *Spec) kinds() map[string][]aKind {
	if s.kindsOf != nil {
		return s.kindsOf
	}
	s.kindsOf = map[string][]aKind{}
	all := asMap(asMap(s.doc["components"])["schemas"])
	under := map[string][]string{}
	for _, name := range sortedKeys(all) {
		for _, b := range list(asMap(all[name])["allOf"]) {
			if ref := text(asMap(b)["$ref"]); ref != "" {
				under[ref] = append(under[ref], name)
			}
		}
	}
	for name := range all {
		base := asMap(all[name])
		if base["discriminator"] == nil || base["oneOf"] != nil || base["anyOf"] != nil {
			continue
		}
		values, had := map[string]string{}, map[string]bool{schemas + name: true}
		for value, ref := range asMap(asMap(base["discriminator"])["mapping"]) {
			values[text(ref)] = value
		}
		var out []aKind
		for next := under[schemas+name]; len(next) > 0; next = next[1:] {
			ref := schemas + next[0]
			if had[ref] {
				continue
			}
			had[ref] = true
			value := text(asMap(all[next[0]])["x-ms-discriminator-value"])
			if value == "" {
				value = values[ref]
			}
			if value == "" {
				value = next[0]
			}
			out = append(out, aKind{ref, value})
			next = append(slices.Clone(next), under[ref]...)
		}
		for ref, value := range values {
			if !had[ref] {
				out = append(out, aKind{ref, value})
			}
		}
		slices.SortFunc(out, func(a, b aKind) int { return strings.Compare(a.ref, b.ref) })
		s.kindsOf[schemas+name] = out
	}
	return s.kindsOf
}

// secret is that a schema says of a value that it is one: x-ms-secret, x-sensitive or
// another word like them, or the format "password". The schema can be a reference, and
// what it refers to or a part of it can say so too.
func (s *Spec) secret(from []source) bool {
	var says func(v any, depth int) bool
	says = func(v any, depth int) bool {
		m := asMap(v)
		for key, is := range m {
			if is == true && strings.HasPrefix(key, "x-") && (strings.Contains(key, "secret") || strings.Contains(key, "sensitive")) {
				return true
			}
		}
		if text(m["format"]) == "password" {
			return true
		}
		if depth > deepest {
			return false
		}
		if m["$ref"] != nil {
			return says(s.follow(v), depth+1)
		}
		return slices.ContainsFunc(slices.Concat(list(m["allOf"]), list(m["oneOf"]), list(m["anyOf"])), func(part any) bool { return says(part, depth+1) })
	}
	return slices.ContainsFunc(from, func(one source) bool { return says(one.schema, 0) })
}

func (s *Spec) listed(from []source) bool {
	return !slices.ContainsFunc(from, func(one source) bool {
		m := s.follow(one.schema)
		for len(list(m["enum"])) == 0 && m["items"] != nil {
			m = s.follow(m["items"])
		}
		for len(list(m["enum"])) == 0 && len(list(m["allOf"])) == 1 {
			m = s.follow(list(m["allOf"])[0])
		}
		return len(list(m["enum"])) == 0
	})
}

// kindOf is what a value is by all of these schemas, or empty if they don't
// agree or leave it open.
func (s *Spec) kindOf(from []source) string {
	kinds := map[string]bool{}
	for _, one := range from {
		s.addKinds(one.schema, kinds, 0)
	}
	if delete(kinds, ""); len(kinds) == 1 {
		return sortedKeys(kinds)[0]
	}
	return ""
}

func (s *Spec) addKinds(v any, out map[string]bool, depth int) {
	m := s.follow(v)
	kind := text(m["type"])
	switch {
	case kind == "integer":
		kind = "number"
	case kind == "array" || kind == "" && m["items"] != nil:
		kind = "array"
	case len(asMap(m["properties"])) > 0:
		kind = "object"
	case (kind == "object" || kind == "") && (asMap(m["additionalProperties"]) != nil || asMap(m["patternProperties"]) != nil):
		kind = "map"
	case kind == "object":
		kind = "" // anything, or what the parts say
	}
	if out[kind] = true; depth > deepest {
		return
	}
	for _, word := range []string{"allOf", "oneOf", "anyOf"} {
		for _, b := range list(m[word]) {
			s.addKinds(b, out, depth+1)
		}
	}
}

// schemas is where an OpenAPI document has them.
const schemas = "#/components/schemas/"

// pointed is v with each reference as OpenAPI writes it.
func pointed(v any) any {
	switch v := v.(type) {
	case []any:
		out := make([]any, len(v))
		for i, e := range v {
			out[i] = pointed(e)
		}
		return out
	case map[string]any:
		out := map[string]any{}
		for k, e := range v {
			if ref, ok := e.(string); ok && k == "$ref" {
				out[k] = schemas + ref
			} else {
				out[k] = pointed(e)
			}
		}
		return out
	}
	return v
}
