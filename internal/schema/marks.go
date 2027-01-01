package schema

import (
	"maps"
	"slices"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"
)

// Azure says more about a property than OpenAPI can. x-ms-mutability has when
// a value can be given and seen (create, update, read), and all three are the
// same as none:
// https://github.com/Azure/autorest/blob/main/docs/extensions/readme.md#x-ms-mutability
//
// x-ms-secret is for a value that must not be in an answer:
// https://github.com/Azure/autorest/blob/main/docs/extensions/readme.md#x-ms-secret
const (
	mutability = "x-ms-mutability"
	secret     = "x-ms-secret"
)

// extension is an extension of a property. It can stand beside a reference, and
// there it is about this property and not about everything else of the kind.
func extension(p *openapi3.SchemaRef, name string) any {
	if v := p.Extensions[name]; v != nil || p.Value == nil {
		return v
	}
	return p.Value.Extensions[name]
}

// Mutability is what x-ms-mutability says of a property, or nil.
func Mutability(p *openapi3.SchemaRef) []string {
	list, _ := extension(p, mutability).([]any)
	var out []string
	for _, v := range list {
		if s, ok := v.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// ReadOnly says whether only the API sets a property. What a part of an allOf
// says is said of the whole.
func ReadOnly(p *openapi3.SchemaRef) bool {
	return p.Value != nil && (p.Value.ReadOnly || slices.ContainsFunc(p.Value.AllOf, ReadOnly)) || slices.Equal(Mutability(p), []string{"read"})
}

// Hidden says whether the API takes a property and never shows it again.
func Hidden(p *openapi3.SchemaRef) bool {
	if p.Value == nil || ReadOnly(p) {
		return false
	}
	never, _ := extension(p, secret).(bool)
	how := Mutability(p)
	return never || p.Value.WriteOnly || len(how) > 0 && !slices.Contains(how, "read")
}

// Fixed says whether the API takes a property only in a create.
func Fixed(p *openapi3.SchemaRef) bool {
	how := Mutability(p)
	return len(how) > 0 && !ReadOnly(p) && !slices.Contains(how, "update")
}

// Secret says whether the spec calls a value a secret: x-ms-secret of Azure,
// x-sensitive of Cloudflare and others like them, and the format "password". What is
// said of the elements of a list, of the values of a map or of one of the kinds that
// a value can have, is said of the whole.
//
// A value that is writeOnly is none for that alone. At AWS the bucket that the code
// of a function came from is write-only too.
func Secret(p *openapi3.SchemaRef) bool { return secretIn(p, map[*openapi3.Schema]bool{}) }

func secretIn(p *openapi3.SchemaRef, seen map[*openapi3.Schema]bool) bool {
	if p == nil {
		return false
	}
	s := p.Value
	if saysSecret(p.Extensions) || s != nil && (saysSecret(s.Extensions) || s.Format == "password") {
		return true
	}
	if s == nil || seen[s] {
		return false
	}
	seen[s] = true
	return slices.ContainsFunc(append(slices.Concat(s.AllOf, s.OneOf, s.AnyOf), s.Items, s.AdditionalProperties.Schema), func(in *openapi3.SchemaRef) bool {
		return secretIn(in, seen)
	})
}

// Listed says whether the spec lists the values that something can have, or that the
// elements of a list can.
func Listed(s *openapi3.Schema) bool {
	s = Said(s)
	return s != nil && (len(s.Enum) > 0 || s.Items != nil && s.Items.Value != nil && len(Said(s.Items.Value).Enum) > 0)
}

func saysSecret(extensions map[string]any) bool {
	for name, v := range extensions {
		if v == true && (strings.HasSuffix(name, "-secret") || strings.HasSuffix(name, "-sensitive")) {
			return true
		}
	}
	return false
}

// SecretInside calls f for every property in a value that the schema leaves open,
// with its path by the names of attributes and whether the spec calls it a secret.
// No attribute can say it of these.
func SecretInside(s *openapi3.Schema, f func(path []string, p *openapi3.SchemaRef, marked bool)) {
	seen := map[*openapi3.Schema]bool{}
	var walk func(s *openapi3.Schema, path []string)
	walk = func(s *openapi3.Schema, path []string) {
		if s == nil || seen[s] {
			return
		}
		seen[s] = true
		for _, name := range slices.Sorted(maps.Keys(s.Properties)) {
			p, at := s.Properties[name], append(slices.Clip(path), ToSnakeCase(name))
			f(at, p, Secret(p))
			if p != nil {
				walk(p.Value, at)
			}
		}
		for _, in := range append(slices.Concat(s.AllOf, s.OneOf, s.AnyOf), s.Items, s.AdditionalProperties.Schema) {
			if in != nil {
				walk(in.Value, path)
			}
		}
	}
	walk(s, nil)
}
