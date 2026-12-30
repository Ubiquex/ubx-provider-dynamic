package schema

import (
	"slices"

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
