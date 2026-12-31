package dynserver

import (
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"

	"github.com/ubiquex/ubx-provider-dynamic/internal/discoverydoc"
	"github.com/ubiquex/ubx-provider-dynamic/internal/resourcemap"
	"github.com/ubiquex/ubx-provider-dynamic/internal/restexec"
	uschema "github.com/ubiquex/ubx-provider-dynamic/internal/schema"
)

// needs is what an operation wants besides its path and its body.
type needs struct {
	query string
	// open are the required parameters that nothing here has a value for.
	open []string
	// match is that it wants an If-Match header, and fresh that it knows
	// If-None-Match.
	match, fresh bool
	// empty is that a read or a delete has to have a body, and that nothing has to
	// be in it. Cloudflare says so of most of its deletes. body is what has to be
	// in it otherwise.
	empty bool
	body  []string
	// whole are the parameters of the path that go into it with their slashes.
	whole []string
}

// apiVersion is the parameter with which Azure wants to know, on nearly every
// call, which version of the API is meant. The spec that a type comes from is
// the version that its schema is right for. Few specs say so at the parameter
// itself, and all of them have it as their own version.
const apiVersion = "api-version"

// needsOf has what every operation of a resource needs. Only a required
// parameter is in a query, and only if the spec leaves no choice of its value.
func needsOf(doc *openapi3.T, res resourcemap.Resource) map[*openapi3.Operation]needs {
	out := map[*openapi3.Operation]needs{}
	for _, path := range []string{res.CreatePath, res.ReadPath} {
		item := doc.Paths.Find(path)
		if item == nil {
			continue
		}
		for _, op := range item.Operations() {
			out[op] = needsIn(doc, item, op)
		}
	}
	return out
}

func needsIn(doc *openapi3.T, item *openapi3.PathItem, op *openapi3.Operation) needs {
	var q needs
	values := url.Values{}
	for _, ref := range append(slices.Clone(op.Parameters), item.Parameters...) {
		p := ref.Value
		if p != nil && p.In == openapi3.ParameterInPath && p.Extensions["x-ms-skip-url-encoding"] == true {
			q.whole = append(q.whole, p.Name)
		}
		if p != nil && p.In == openapi3.ParameterInHeader {
			q.match = q.match || p.Required && strings.EqualFold(p.Name, "If-Match")
			q.fresh = q.fresh || strings.EqualFold(p.Name, "If-None-Match")
		}
		if p == nil || p.In != openapi3.ParameterInQuery || !p.Required || values.Has(p.Name) || slices.Contains(q.open, p.Name) {
			continue // the ones of the operation come first and count
		}
		if discoverydoc.OwnOf(op).Query[p.Name] != "" {
			continue // an attribute has it
		}
		if v, ok := onlyValue(doc, p); ok {
			values.Set(p.Name, v)
		} else {
			q.open = append(q.open, p.Name)
		}
	}
	q.query = values.Encode()
	if op == item.Get || op == item.Delete {
		q.empty, q.body = bodyOf(op)
	}
	return q
}

// bodyOf is what a read or a delete has to have in its body.
func bodyOf(op *openapi3.Operation) (empty bool, needs []string) {
	if op.RequestBody == nil || op.RequestBody.Value == nil || !op.RequestBody.Value.Required {
		return false, nil
	}
	is := resourcemap.RequestBodySchema(op)
	if is == nil {
		return true, nil // the spec doesn't say what it is
	}
	if o := uschema.Object(is); o != nil {
		return len(o.Required) == 0, o.Required
	}
	if said := uschema.Said(is); said.Type != nil && !said.Type.Is("object") {
		return false, []string{said.Type.Slice()[0]}
	}
	return true, nil
}

func onlyValue(doc *openapi3.T, p *openapi3.Parameter) (string, bool) {
	var allowed []any
	if p.Schema != nil && p.Schema.Value != nil {
		allowed = p.Schema.Value.Enum
	}
	if len(allowed) == 1 {
		return fmt.Sprint(allowed[0]), true
	}
	if p.Name == apiVersion && doc.Info != nil && doc.Info.Version != "" && (len(allowed) == 0 || slices.Contains(allowed, any(doc.Info.Version))) {
		return doc.Info.Version, true
	}
	return "", false
}

// address is where op is sent to.
func (rt *ResourceType) address(template string, op *openapi3.Operation, params map[string]string) (string, error) {
	q, own := rt.Needs[op], discoverydoc.OwnOf(op)
	if own.Path != "" {
		template = own.Path
	}
	path, err := restexec.BuildPath(template, params, q.whole...)
	if err != nil {
		return "", err
	}
	if len(q.open) > 0 {
		return "", fmt.Errorf("the API requires the query parameter %s, and its spec doesn't say which value is meant. Nothing was sent", strings.Join(q.open, ", "))
	}
	if query := withQuery(q.query, own, params); query != "" {
		path += "?" + query
	}
	return path, nil
}

// queryNotes says which changes can't be made for want of a parameter. If it is
// a create, a read or a delete, there is no such type (NotOffered).
func queryNotes(rt *ResourceType) []string {
	var out []string
	for _, w := range rt.Updates {
		if open := rt.Needs[w.op].open; len(open) > 0 {
			out = append(out, fmt.Sprintf("[build] %s: update requires the query parameter %s, and the spec doesn't say which value is meant", rt.TypeName, strings.Join(open, ", ")))
		}
	}
	return out
}
