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
	Real     string
	Children Tree
	// ReadOnly is what only the API sets, and CreateOnly what a change can't
	// touch. Each is about this property and what is inside it, and not about
	// the object that it is in. WriteOnly is what the API never shows again.
	ReadOnly, CreateOnly, WriteOnly bool
	// Masked is that an answer can have something in the place of a value that
	// is never shown, like "****". It is not the value.
	Masked bool
	// Required is that an object of this kind has to have the property.
	// Nullable is that the API takes a null for it.
	Required, Nullable bool
	// Told is that the schema says what is in the object. If it has no names
	// all the same, there is no attribute for any of it.
	Told bool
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
func Of(s *openapi3.Schema, t tftypes.Type, about func(*openapi3.SchemaRef, *Name)) Tree {
	if s == nil {
		return nil
	}
	switch t := t.(type) {
	case tftypes.List:
		if s.Items == nil {
			return nil
		}
		return Of(s.Items.Value, t.ElementType, about)
	case tftypes.Map:
		if s.AdditionalProperties.Schema == nil {
			return nil
		}
		in := Of(s.AdditionalProperties.Schema.Value, t.ElementType, about)
		if len(in) == 0 {
			return nil
		}
		return Tree{every: {Children: in}}
	}
	obj, ok := t.(tftypes.Object)
	if !ok {
		return nil
	}
	required := map[string]bool{}
	alwaysRequired(s, required, map[*openapi3.Schema]bool{})
	out := Tree{}
	EachProperty(s, func(name string, p *openapi3.SchemaRef) {
		attr := uschema.ToSnakeCase(name)
		at, ok := obj.AttributeTypes[attr]
		if !ok || p == nil || p.Value == nil {
			return
		}
		if out[attr] == nil {
			out[attr] = &Name{Real: name, Required: required[name]}
			about(p, out[attr])
		}
		// Two branches can have the property, each with something else in it.
		out[attr].Children = Join(out[attr].Children, Of(p.Value, at, about))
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

// alwaysRequired collects what every value of s has to have. A branch of a
// oneOf or an anyOf can't say that.
func alwaysRequired(s *openapi3.Schema, out map[string]bool, seen map[*openapi3.Schema]bool) {
	if s == nil || seen[s] {
		return
	}
	seen[s] = true
	for _, name := range s.Required {
		out[name] = true
	}
	for _, b := range s.AllOf {
		alwaysRequired(b.Value, out, seen)
	}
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
			if val, ok := t[n.Real]; ok && !n.Masked {
				out[attr] = ToAttributes(val, n.Children)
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

// Same says whether two values are the same in JSON.
func Same(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}
