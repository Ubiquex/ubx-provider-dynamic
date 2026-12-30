package dynserver

import (
	"maps"
	"slices"
	"strings"
	"unicode"

	"github.com/getkin/kin-openapi/openapi3"

	uschema "github.com/ubiquex/ubx-provider-dynamic/internal/schema"
)

// An answer is the thing itself, or it has the thing in one of its properties:
// Cloudflare has it in result, beside success and errors, and DigitalOcean a
// droplet in droplet. The spec has no word for that.
//
// holder is the property that has the thing, or "" if the answer is the thing.
// An answer that says what it is called, or that has a property which the
// request takes too, is the thing. Otherwise it is the object that has the most
// in common with the request, and if none has anything, the only one that says
// what it is called, or that is alone beside success and errors.
func holder(answer, request *openapi3.Schema) string {
	in, takes := propertiesOf(answer), propertiesOf(request)
	shared := func(props openapi3.Schemas) (n int) {
		for name := range props {
			if takes[name] != nil {
				n++
			}
		}
		return n
	}
	if len(in) == 0 || called(in) {
		return ""
	}
	best, most, named, objects := "", 0, []string{}, []string{}
	for _, name := range slices.Sorted(maps.Keys(in)) {
		props := ofOne(in[name].Value)
		if len(props) == 0 || name == "errors" || name == "messages" {
			continue
		}
		objects = append(objects, name)
		if n := shared(props); n > most {
			best, most = name, n
		}
		if called(props) {
			named = append(named, name)
		}
	}
	switch own := shared(in); {
	case own > 0 && own >= most:
		// Datadog takes and shows data. There the request says that data is
		// what the thing is in, and its own property is no other thing.
		if len(objects) == 1 && len(takes) == 1 && takes[objects[0]] != nil && (called(propertiesOf(in[objects[0]].Value)) || propertiesOf(in[objects[0]].Value)["attributes"] != nil) {
			return objects[0]
		}
		return ""
	case best != "":
		return best
	case len(named) == 1:
		return named[0]
	case len(objects) == 1 && saysWhetherItWorked(answer):
		return objects[0]
	}
	return ""
}

// wrapper is the holder that isn't part of the thing. If a request has it too,
// it belongs to the thing, as data does at Datadog.
func wrapper(answer, request *openapi3.Schema) string {
	name := holder(answer, request)
	if propertiesOf(request)[name] != nil {
		return ""
	}
	return name
}

// saysWhetherItWorked is that an answer has success beside the thing. The API can
// then refuse something with a 200.
func saysWhetherItWorked(answer *openapi3.Schema) bool {
	in := propertiesOf(answer)
	return in["success"] != nil && uschema.Said(in["success"].Value).Type.Is("boolean")
}

func propertiesOf(s *openapi3.Schema) openapi3.Schemas {
	if s == nil {
		return nil
	}
	o := uschema.Object(s, false)
	if o == nil {
		return nil
	}
	return o.Properties
}

// called is that there is a plain value that says which thing it is.
func called(props openapi3.Schemas) bool {
	for name, p := range props {
		if w := wordsOf(name); (isID(w) || w[len(w)-1] == "name" && len(w) == 1) && len(w) == 1 && isPlain(p) {
			return true
		}
	}
	return false
}

func isPlain(p *openapi3.SchemaRef) bool {
	if p == nil || p.Value == nil {
		return false
	}
	said := uschema.Said(p.Value)
	if branches := slices.Concat(said.OneOf, said.AnyOf); said.Type == nil && len(branches) > 0 {
		return !slices.ContainsFunc(branches, func(b *openapi3.SchemaRef) bool { return !isPlain(b) })
	}
	return said.Type.Is("string") || said.Type.Is("integer") || said.Type.Is("number")
}

// wordsOf are the words of a name in lower case: team_slug, teamSlug and
// team-slug have the same two.
func wordsOf(name string) []string {
	var out []string
	var last rune
	for _, r := range name {
		switch {
		case !unicode.IsLetter(r) && !unicode.IsDigit(r):
			last = 0
			continue
		case last == 0 || unicode.IsUpper(r) && !unicode.IsUpper(last):
			out = append(out, "")
		}
		out[len(out)-1] += strings.ToLower(string(r))
		last = r
	}
	if len(out) == 0 {
		return []string{""}
	}
	return out
}
