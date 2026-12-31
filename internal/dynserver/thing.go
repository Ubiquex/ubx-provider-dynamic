package dynserver

import (
	"maps"
	"slices"
	"strings"
	"sync"
	"unicode"

	"github.com/getkin/kin-openapi/openapi3"

	"github.com/ubiquex/ubx-provider-dynamic/internal/discoverydoc"
	"github.com/ubiquex/ubx-provider-dynamic/internal/resourcemap"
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
		if about, ok := strings.CutSuffix(name, "_info"); len(props) == 0 || name == "errors" || name == "messages" || ok && in[about] != nil {
			continue // result_info is about result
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

// wrapper is the path of the holder that isn't part of the thing. If a request
// has it too, it belongs to the thing, as data does at Datadog. There can be one
// inside another: Cloudflare answers with result.gre_tunnel.
func wrapper(answer, request *openapi3.Schema) []string {
	var at []string
	for {
		name := holder(answer, request)
		// The endpoint of a CDN endpoint at DigitalOcean is a host name in the
		// request, and in the answer the thing.
		if p := propertiesOf(request)[name]; name == "" || p != nil && !isPlain(p) {
			return at
		}
		at, answer = append(at, name), propertiesOf(answer)[name].Value
	}
}

// saysWhetherItWorked is that an answer has success beside the thing. The API can
// then refuse something with a 200.
func saysWhetherItWorked(answer *openapi3.Schema) bool {
	in := propertiesOf(answer)
	return in["success"] != nil && uschema.Said(in["success"].Value).Type.Is("boolean")
}

// InAnswers finds the thing in the answers that a data source has. There is no
// request to compare with, so it is what is alone in the answer, or alone beside
// success and what comes with it. A name that requests of the same API have too isn't a wrapper, as for
// a resource.
func InAnswers(doc *openapi3.T) func(*openapi3.Schema) *openapi3.Schema {
	requests := sync.OnceValue(func() openapi3.Schemas {
		all := openapi3.Schemas{}
		for _, item := range doc.Paths.Map() {
			for _, op := range item.Operations() {
				// Two requests of Cloudflare have success and result in the spec. It is
				// the answer that was put in the wrong place.
				if body := resourcemap.RequestBodySchema(op); !saysWhetherItWorked(body) {
					maps.Copy(all, propertiesOf(body))
				}
			}
		}
		return all
	})
	return func(answer *openapi3.Schema) *openapi3.Schema {
		for takes := requests(); ; {
			in, name := propertiesOf(answer), holder(answer, nil)
			if name == "" || takes[name] != nil || kind(in[name].Value) != "object" || !beside(in, name) {
				return answer
			}
			answer = in[name].Value
		}
	}
}

// beside is that nothing is lost without what is around a property.
func beside(in openapi3.Schemas, name string) bool {
	for other := range in {
		around := in["success"] != nil && (slices.Contains([]string{"success", "errors", "messages"}, other) || strings.HasSuffix(other, "_info"))
		if around == (other == name) {
			return false
		}
	}
	return true
}

// place is where the answer to an operation has the thing.
type place struct {
	in []string // the wrapper, or nil
	// worked is the property that says whether the request worked, or "".
	worked string
	// thing is that the answer to a write shows the thing as a read does. If it
	// doesn't, a read has to.
	thing bool
}

// unwrap finds the wrappers of the operations, and gives back the schema of the
// thing that a read shows.
func (rt *ResourceType) unwrap(doc *openapi3.T) *openapi3.Schema {
	rt.places = map[*openapi3.Operation]place{}
	look := func(op *openapi3.Operation, takes *openapi3.Schema) *openapi3.Schema {
		_, answer := resourcemap.ResponseSchema(op)
		p := place{in: wrapper(answer, takes)}
		if discoverydoc.At(doc) != "" && propertiesOf(answer)["errorCode"] == nil {
			p.in = nil // Google answers with the thing, or with an operation. Only the portals of Apigee have more
		}
		if saysWhetherItWorked(answer) {
			p.worked = "success"
		}
		rt.places[op] = p
		for _, name := range p.in {
			answer = propertiesOf(answer)[name].Value
		}
		if list := uschema.Said(answer); resourcemap.TakesList(op) && list != nil && list.Items != nil {
			return list.Items.Value // a list of one, as the request was
		}
		return answer
	}
	shown := look(rt.ReadOperation, resourcemap.RequestBodySchema(rt.CreateOperation))
	writes := []*openapi3.Operation{rt.CreateOperation}
	patch, put := rt.changes(doc)
	writes = append(writes, patch, put)
	for _, op := range writes {
		if op == nil {
			continue
		}
		takes := resourcemap.RequestBodySchema(op)
		if len(propertiesOf(takes)) == 0 {
			takes = shown // the answer can have more things than one
		}
		answer := look(op, takes)
		p := rt.places[op]
		p.thing = shows(propertiesOf(answer), propertiesOf(shown), propertiesOf(resourcemap.RequestBodySchema(op))) || len(propertiesOf(answer)) == 0 && p.in == nil
		rt.places[op] = p
	}
	if rt.DeleteOperation != nil {
		look(rt.DeleteOperation, nil)
	}
	return shown
}

// shows is that the answer to a write has something of the thing, and all of
// it that the request can set, and that nothing in it is of another kind than in
// a read. At Cloudflare the ID of a DLP profile is a number in one and a text in
// the other.
func shows(answer, thing, takes openapi3.Schemas) bool {
	return len(thing) == 0 || slices.ContainsFunc(slices.Collect(maps.Keys(thing)), func(name string) bool { return answer[name] != nil }) && whole(answer, thing, takes, 0)
}

// whole is that nothing is missing in an answer, in its objects neither. Datadog
// answers some creates with the ID and the type in data, without its attributes.
func whole(answer, thing, takes openapi3.Schemas, depth int) bool {
	for name, p := range thing {
		if other := answer[name]; other != nil {
			if a, b := kind(other.Value), kind(p.Value); a != "" && b != "" && a != b {
				return false
			} else if a == "object" && b == "object" && takes[name] != nil && depth < 4 &&
				!whole(propertiesOf(other.Value), propertiesOf(p.Value), propertiesOf(takes[name].Value), depth+1) {
				return false
			}
		} else if takes[name] != nil {
			return false
		}
	}
	return true
}

// kind is what a value is, with the kind of its elements if it is a list, or ""
// if the schema leaves that open.
func kind(s *openapi3.Schema) string {
	is := uschema.Said(s)
	switch {
	case is == nil:
		return ""
	case uschema.Object(is) != nil:
		return "object"
	case is.Type == nil || len(*is.Type) != 1:
		return ""
	case is.Type.Is("array") && is.Items != nil:
		in := kind(is.Items.Value)
		if in == "" {
			return ""
		}
		return "array of " + in
	case is.Type.Is("integer"):
		return "number"
	}
	return (*is.Type)[0]
}

// thingIn is the thing in the answer to an operation.
func (rt *ResourceType) thingIn(op *openapi3.Operation, answer any) any {
	for _, name := range rt.places[op].in {
		m, ok := answer.(map[string]any)
		if !ok {
			break
		}
		answer = m[name]
	}
	if list, ok := answer.([]any); ok && resourcemap.TakesList(op) {
		if len(list) != 1 {
			return nil
		}
		return list[0]
	}
	return answer
}

func propertiesOf(s *openapi3.Schema) openapi3.Schemas {
	if s == nil {
		return nil
	}
	o := uschema.Object(s)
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
