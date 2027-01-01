// Package names keeps what a provider has to know about the properties of a
// resource and a schema of tfplugin can't say: what the API calls each of them,
// who sets it, whether a change can touch it, and whether the API ever shows
// it. The servers for AWS and for the APIs with an OpenAPI spec both use it to
// write requests and to read answers.
package names

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"weak"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	uschema "github.com/ubiquex/ubx-provider-dynamic/internal/schema"
	"github.com/ubiquex/ubx-provider-dynamic/internal/wire"
)

// Tree has a Name for each attribute of an object, by the name of the attribute
// ("queue_arn" -> "QueueArn"), and the same for what is inside it. A list has
// the names of its elements.
//
// The names are recorded and not computed, because snake_case can't be turned
// back: "kms_key_arn" can have been KmsKeyArn or KmsKeyARN.
//
// Something without names here is a single value, or one that the schema leaves
// open (a map of strings, a JSON policy). Its keys belong to the user and go
// both ways as they are. A map of objects has one entry, for every key.
type Tree map[string]*Name

// every is the entry of a map. No attribute is called that.
const every = ""

// Name is one property.
type Name struct {
	Real string
	// Also are other names that the API has for it: one kind of thing in a list has
	// createdAt, and another one created_at. An answer can have either.
	Also     []string
	Children Tree
	// ReadOnly is what only the API sets, and CreateOnly what a change can't
	// touch. Each is about this property and what is inside it, and not about
	// the object that it is in. WriteOnly is what the API never shows again.
	ReadOnly, CreateOnly, WriteOnly bool
	// Moves is what the server gives another value without anybody having changed
	// anything, and Tag is what says which state of the thing a change is for. Only
	// the server sets either of them (internal/owned).
	Moves, Tag bool
	// Secret is that the spec calls it one. Open is what can be in a value that the
	// schema leaves open, where no attribute can say it: each property that the spec
	// calls a secret or that could be one by its name, by its path.
	Secret bool
	Open   []Inside
	// Listed is that the spec lists the values that it can have.
	Listed bool
	// When is what the spec says of a property in a request: create, read and
	// update, or nothing.
	When []string
	// Masked is that an answer can have something in the place of a value that
	// is never shown, like "****". It is not the value.
	Masked bool
	// Required is that an object of this kind has to have the property.
	// Nullable is that the API takes a null for it.
	Required, Nullable bool
	// Only is the text that the schema has for it, if there is just one.
	Only string
	// Keys is for what the API shows in the place of something that a request
	// takes (uschema.ShownAs): the attributes in it that can have the value, the
	// best one first.
	Keys []string
	// Told is that the schema says what is in the object. If it has no names
	// all the same, there is no attribute for any of it.
	Told bool
}

// Called are the names that these objects have for an attribute.
func Called(trees []Tree, attr string) []*Name {
	var out []*Name
	for _, t := range trees {
		if n := t[attr]; n != nil {
			out = append(out, n)
		}
	}
	return out
}

// Within are the names in these objects, and for a map those of its entries.
func Within(all []*Name) []Tree {
	var out []Tree
	for _, n := range all {
		in := n.Children
		if each := in[every]; each != nil && len(in) == 1 {
			in = each.Children
		}
		out = append(out, in)
	}
	return out
}

// Inside is a property in a value that the schema leaves open.
type Inside struct {
	Path   string
	Secret bool // the spec says so
}

// Hides says whether the API never shows some of what the names are for.
func (names Tree) Hides() bool {
	for _, n := range names {
		if n.WriteOnly || n.Children.Hides() {
			return true
		}
	}
	return false
}

// For is the names of an object as they are, and for maps a name for each of
// their keys, which is the key.
func (names Tree) For(objects ...map[string]any) Tree {
	each := names[every]
	if each == nil {
		return names
	}
	out := Tree{}
	for _, o := range objects {
		for key := range o {
			one := *each
			one.Real = key
			out[key] = &one
		}
	}
	return out
}

// Of has the names for a value of type t, which the translator made from s. It
// goes by the type, so that it has a name wherever the translator made an
// attribute and nowhere else. about says of a property who sets it and the rest.
//
// answer is that s is what an answer has. If a request takes something else
// under the same name, the attribute for that is another one (uschema.ShownAs).
func Of(s *openapi3.Schema, t tftypes.Type, answer bool, about func(*openapi3.SchemaRef, *Name)) Tree {
	if s == nil {
		return nil
	}
	switch t := t.(type) {
	case tftypes.List:
		if s = uschema.Said(s); s.Items == nil {
			return nil
		}
		return Of(s.Items.Value, t.ElementType, answer, about)
	case tftypes.Map:
		if s = uschema.Said(s); s.AdditionalProperties.Schema == nil {
			return nil
		}
		in := Of(s.AdditionalProperties.Schema.Value, t.ElementType, answer, about)
		if len(in) == 0 {
			return nil
		}
		return Tree{every: {Children: in}}
	}
	obj, ok := t.(tftypes.Object)
	if !ok {
		return nil
	}
	o := uschema.Object(s)
	if o == nil {
		return nil
	}
	out := Tree{}
	attrs := map[string]bool{}
	for name := range o.Properties {
		attrs[uschema.ToSnakeCase(name)] = true
	}
	for _, name := range uschema.PropertyNames(o) {
		p, attr := o.Properties[name], uschema.ToSnakeCase(name)
		twice := obj.AttributeTypes[uschema.ShownAs(attr)] != nil && !attrs[uschema.ShownAs(attr)]
		if twice && answer {
			attr = uschema.ShownAs(attr)
		}
		if had := out[attr]; had != nil {
			had.Also = append(had.Also, name)
			continue
		}
		if at, ok := obj.AttributeTypes[attr]; ok && p.Value != nil {
			out[attr] = &Name{Real: name, Required: slices.Contains(o.Required, name), Children: Of(p.Value, at, answer, about)}
			out[attr].Secret, out[attr].Listed = uschema.Secret(p), uschema.Listed(p.Value)
			if at.Is(tftypes.DynamicPseudoType) {
				out[attr].Open = open(p.Value)
			}
			about(p, out[attr])
			if twice {
				out[attr].ReadOnly, out[attr].WriteOnly = answer, !answer
				if answer {
					out[attr].Keys = uschema.KeysIn(obj.AttributeTypes[uschema.ToSnakeCase(name)], at)
				}
			}
		}
	}
	return out
}

// opened has what open found. Azure's activities of a pipeline are in many types, and in
// each of their requests. A weak key keeps no document in memory.
var opened sync.Map

func open(s *openapi3.Schema) (out []Inside) {
	key := weak.Make(s)
	if had, ok := opened.Load(key); ok {
		return had.([]Inside)
	}
	defer func() { opened.Store(key, out) }()
	uschema.SecretInside(s, func(path []string, p *openapi3.SchemaRef, marked bool) {
		if p != nil && p.Value != nil && len(p.Value.Properties) == 0 && !p.Value.Type.Is("boolean") && !p.Value.Type.Is("integer") && !p.Value.Type.Is("number") || marked {
			if marked || uschema.SoundsSecret(path...) {
				out = append(out, Inside{strings.Join(path, "."), marked})
			}
		}
	})
	return out
}

// Join adds to names what only more has.
func Join(names, more Tree) Tree {
	if len(names) == 0 {
		return more
	}
	for attr, n := range more {
		if names[attr] == nil {
			names[attr] = n
		} else {
			names[attr].Children = Join(names[attr].Children, n.Children)
		}
	}
	return names
}

// EachProperty calls f for every property of an object, those of its oneOf,
// anyOf and allOf included. Its own come first.
func EachProperty(s *openapi3.Schema, f func(name string, p *openapi3.SchemaRef)) {
	eachProperty(s, f, map[*openapi3.Schema]bool{})
}

// A schema can have itself among the parts of its branches: the kinds of a
// thing say that they are the thing, and the thing lists them.
func eachProperty(s *openapi3.Schema, f func(name string, p *openapi3.SchemaRef), seen map[*openapi3.Schema]bool) {
	if s == nil || seen[s] {
		return
	}
	seen[s] = true
	for _, name := range slices.Sorted(maps.Keys(s.Properties)) {
		f(name, s.Properties[name])
	}
	for _, branches := range []openapi3.SchemaRefs{s.OneOf, s.AnyOf, s.AllOf} {
		for _, b := range branches {
			eachProperty(b.Value, f, seen)
		}
	}
}

// Object converts an object into a map with the names of the attributes. An
// attribute that is unknown is left out, and one that is null is there as nil.
//
// Both matter. An attribute that the provider computes is unknown in every
// create, and wire.ToJSON refuses a whole object for the first one it meets.
// And a planned null where there was a value means that the user took it out,
// which can only be seen if the key is there.
func Object(v tftypes.Value) (map[string]any, error) {
	var m map[string]tftypes.Value
	if err := v.As(&m); err != nil {
		return nil, fmt.Errorf("value is not an object: %w", err)
	}
	out := make(map[string]any, len(m))
	for name, attr := range m {
		if !attr.IsKnown() {
			continue
		}
		jv, err := wire.ToJSON(attr)
		if err != nil {
			return nil, fmt.Errorf("field %q: %w", name, err)
		}
		out[name] = jv
	}
	return out, nil
}

// ToAPI gives the keys of a value the names that the API has for them. A value
// without names stays as it is.
//
// A property that is null is one that nobody set: every attribute of an object
// has a value on the way here, set or not. The API takes no null for it, so it
// is left out. Where a user writes a null in a value without names, it stays.
//
// What only the API sets is left out too, and only that: the rest of an object
// that has such a property inside is sent.
func ToAPI(v any, names Tree) any {
	if len(names) == 0 {
		return v
	}
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		names := names.For(t)
		for k, val := range t {
			if n := names[k]; n != nil && val != nil && !n.ReadOnly {
				out[n.Real] = ToAPI(val, n.Children)
			}
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, e := range t {
			out[i] = ToAPI(e, names)
		}
		return out
	}
	return v
}

// Settable is a value without what only the API sets. An object that has
// nothing else in it is left out as a whole, and one that somebody wrote with
// nothing in it stays.
func Settable(v any, names Tree) any {
	if len(names) == 0 {
		return v
	}
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		names := names.For(t)
		for k, val := range t {
			n := names[k]
			if n == nil || n.ReadOnly {
				continue
			}
			in := Settable(val, n.Children)
			if left, ok := in.(map[string]any); ok && !hasAny(left) && hasAny(val) {
				continue
			}
			out[k] = in
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, e := range t {
			out[i] = Settable(e, names)
		}
		return out
	}
	return v
}

func hasAny(v any) bool {
	m, _ := v.(map[string]any)
	for _, e := range m {
		if e != nil {
			return true
		}
	}
	return false
}

// ToAttributes is the way back. It leaves out what the API answers with and the
// schema doesn't have, and what stands there for a value that isn't shown.
func ToAttributes(v any, names Tree) any {
	if len(names) == 0 {
		return v
	}
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for attr, n := range names.For(t) {
			val, ok := t[n.Real]
			for _, also := range n.Also {
				if val == nil && t[also] != nil {
					val, ok = t[also], true
				}
			}
			if ok && !n.Masked {
				out[attr] = ToAttributes(val, n.Children)
				if is := n.key(out[attr]); is != nil {
					out[strings.TrimSuffix(attr, uschema.ShownAs(""))] = is
				}
			}
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, e := range t {
			out[i] = ToAttributes(e, names)
		}
		return out
	}
	return v
}

// key is what a request takes for something that the API shows as an object, or
// nil if it isn't in there.
func (n *Name) key(shown any) any {
	if n == nil {
		return nil
	}
	switch shown := shown.(type) {
	case []any:
		out := make([]any, len(shown))
		for i, e := range shown {
			if out[i] = n.key(e); out[i] == nil {
				return nil
			}
		}
		if len(n.Keys) > 0 {
			return out
		}
	case map[string]any:
		for _, name := range n.Keys {
			if shown[name] != nil {
				return shown[name]
			}
		}
	}
	return nil
}

// Same says whether two values are the same in JSON.
func Same(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}
