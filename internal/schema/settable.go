package schema

import (
	"github.com/getkin/kin-openapi/openapi3"
)

// Settable is a value in a request, as the API has it, without what the schema
// of the request says is only for reading.
//
// The names of a resource say so already for each attribute, and two things
// they can't know. One is an object that is inside itself, like the address
// that a network interface has, which has its interface: where it comes again
// the attribute is open. The other is a property that is only for reading in
// one kind of a thing and not in another. The value says which kind it is.
//
// An object that has nothing else in it is left out.
func Settable(v any, s *openapi3.Schema) any { return settable(v, s, false) }

func settable(v any, s *openapi3.Schema, inside bool) any {
	switch v := v.(type) {
	case []any:
		if s = Said(s); s == nil || s.Items == nil {
			return v
		}
		out := make([]any, len(v))
		for i, e := range v {
			out[i] = settable(e, s.Items.Value, inside)
		}
		return out
	case map[string]any:
		o := Object(kindOf(s, v), inside)
		if o == nil {
			values := Said(s)
			if values == nil || values.AdditionalProperties.Schema == nil {
				return v
			}
			out := make(map[string]any, len(v))
			for k, e := range v {
				out[k] = settable(e, values.AdditionalProperties.Schema.Value, inside)
			}
			return out
		}
		out := make(map[string]any, len(v))
		for k, e := range v {
			p := o.Properties[k]
			if p == nil || p.Value == nil {
				out[k] = e
				continue
			}
			if ReadOnly(p) {
				continue
			}
			in := settable(e, p.Value, inside || Joined(p))
			if left, ok := in.(map[string]any); ok && len(left) == 0 && len(e.(map[string]any)) > 0 {
				continue
			}
			out[k] = in
		}
		return out
	}
	return v
}

// kindOf is the kind of s that a value says it is, or s.
func kindOf(s *openapi3.Schema, v map[string]any) *openapi3.Schema {
	if s != nil && s.Discriminator != nil {
		is, _ := v[s.Discriminator.PropertyName].(string)
		if kind := s.Discriminator.Mapping[is].Value; is != "" && kind != nil {
			return kind
		}
	}
	return s
}
