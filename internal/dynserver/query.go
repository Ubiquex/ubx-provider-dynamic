package dynserver

import (
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"

	"github.com/ubiquex/ubx-provider-dynamic/internal/resourcemap"
	"github.com/ubiquex/ubx-provider-dynamic/internal/restexec"
)

// query is what the address of an operation needs after its path.
type query struct {
	text string
	// open are the required parameters that nothing here has a value for.
	open []string
}

// apiVersion is the parameter with which Azure wants to know, on nearly every
// call, which version of the API is meant. The spec that a type comes from is
// the version that its schema is right for. Few specs say so at the parameter
// itself, and all of them have it as their own version.
const apiVersion = "api-version"

// queries has the query of every operation of a resource. Only a required
// parameter is in one, and only if the spec leaves no choice of its value.
func queries(doc *openapi3.T, res resourcemap.Resource) map[*openapi3.Operation]query {
	out := map[*openapi3.Operation]query{}
	for _, path := range []string{res.CreatePath, res.ReadPath} {
		item := doc.Paths.Find(path)
		if item == nil {
			continue
		}
		for _, op := range item.Operations() {
			out[op] = queryOf(doc, item, op)
		}
	}
	return out
}

func queryOf(doc *openapi3.T, item *openapi3.PathItem, op *openapi3.Operation) query {
	var q query
	values := url.Values{}
	for _, ref := range append(slices.Clone(op.Parameters), item.Parameters...) {
		p := ref.Value
		if p == nil || p.In != openapi3.ParameterInQuery || !p.Required || values.Has(p.Name) || slices.Contains(q.open, p.Name) {
			continue // the ones of the operation come first and count
		}
		if v, ok := onlyValue(doc, p); ok {
			values.Set(p.Name, v)
		} else {
			q.open = append(q.open, p.Name)
		}
	}
	q.text = values.Encode()
	return q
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
	path, err := restexec.BuildPath(template, params)
	if err != nil {
		return "", err
	}
	q := rt.Queries[op]
	if len(q.open) > 0 {
		return "", fmt.Errorf("the API requires the query parameter %s, and its spec doesn't say which value is meant. Nothing was sent", strings.Join(q.open, ", "))
	}
	if q.text != "" {
		path += "?" + q.text
	}
	return path, nil
}

// queryNotes says which operations can't be called for want of a parameter.
func queryNotes(rt *ResourceType) []string {
	var out []string
	note := func(name string, op *openapi3.Operation) {
		if open := rt.Queries[op].open; op != nil && len(open) > 0 {
			out = append(out, fmt.Sprintf("[build] %s: %s requires the query parameter %s, and the spec doesn't say which value is meant", rt.TypeName, name, strings.Join(open, ", ")))
		}
	}
	note("create", rt.CreateOperation)
	note("read", rt.ReadOperation)
	for _, w := range rt.Updates {
		note("update", w.op)
	}
	note("delete", rt.DeleteOperation)
	return out
}
