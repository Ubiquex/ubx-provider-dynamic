package dynserver

import (
	"maps"
	"slices"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/ubiquex/ubx-provider-dynamic/internal/names"
	"github.com/ubiquex/ubx-provider-dynamic/internal/resourcemap"
	uschema "github.com/ubiquex/ubx-provider-dynamic/internal/schema"
)

// write is an operation that makes or changes a resource.
type write struct {
	method string
	op     *openapi3.Operation
	// takes has what the body of this operation can have. The operations of
	// one resource don't take the same: a PATCH can be for the tags alone.
	takes names.Tree
	// merges is that the body is a JSON merge patch, where a null takes
	// something out, and partial that nothing in it is required.
	merges, partial bool
	azure           bool
}

// nameAll finds the names for the resource and for each of its requests.
func (rt *ResourceType) nameAll(doc *openapi3.T) {
	_, shown := resourcemap.ResponseSchema(rt.ReadOperation)
	made := resourcemap.RequestBodySchema(rt.CreateOperation)
	rt.Names = names.Join(rt.namesIn(shown), rt.namesIn(made))
	rt.Create = &write{method: rt.CreateMethod, op: rt.CreateOperation, takes: rt.namesIn(made)}
	requests := []names.Tree{rt.Create.takes}
	if item := doc.Paths.Find(rt.ReadPath); item != nil {
		for _, w := range []*write{{method: "PATCH", op: item.Patch}, {method: "PUT", op: item.Put}} {
			body := resourcemap.RequestBodySchema(w.op)
			if body == nil {
				continue // there is no such operation, or nothing that it takes
			}
			w.azure = azure(doc)
			w.partial = w.op.Extensions["x-kubernetes-action"] == "patch"
			w.merges = w.method == "PATCH" && (w.azure || w.partial)
			w.takes = rt.namesIn(body)
			if w.partial && len(w.takes) == 0 {
				w.takes = rt.namesIn(made) // Kubernetes says of the body of a PATCH only that it is an object
			}
			rt.Updates = append(rt.Updates, w)
			requests = append(requests, w.takes)
		}
	}
	for _, takes := range requests {
		complete(takes, rt.Names)
	}
	settle(rt.Names, requests)
}

// azure says whether this is an API of Azure Resource Manager. A PATCH there is
// a JSON merge patch, whatever type the spec has for it:
// https://github.com/microsoft/api-guidelines/blob/vNext/azure/Guidelines.md
func azure(doc *openapi3.T) bool {
	return slices.ContainsFunc(doc.Servers, func(s *openapi3.Server) bool { return strings.Contains(s.URL, "management.azure.com") })
}

// complete gives an object in a request the names of the answer where the
// request says nothing about what is in it.
func complete(takes, all names.Tree) {
	for attr, n := range takes {
		if one := all[attr]; one != nil && len(n.Children) == 0 {
			n.Children = one.Children.Clone()
		} else if one != nil {
			complete(n.Children, one.Children)
		}
	}
}

// settle says what only the API sets: what no request takes. An answer can call
// a property read-only that a request with a schema of its own requires, as for
// the user name in a credential of Azure Automation.
func settle(all names.Tree, requests []names.Tree) {
	for attr, n := range all {
		var in []names.Tree
		n.ReadOnly = true
		for _, takes := range requests {
			if t := takes[attr]; t != nil && !t.ReadOnly {
				n.ReadOnly = false
				in = append(in, t.Children)
			}
		}
		if !n.ReadOnly {
			settle(n.Children, in)
		}
	}
}

// lost is what the user wrote and a create can't say. It would be reported as
// made, and it isn't.
func (rt *ResourceType) lost(planned tftypes.Value) []string {
	m, err := names.Object(planned)
	if err != nil {
		return nil // the body says so
	}
	for _, attr := range carryForwardFields(rt) {
		delete(m, attr)
	}
	return misses(m, rt.Create.takes, rt.Names, "")
}

// misses are the paths of what v has and a request with takes can't say.
func misses(v any, takes, all names.Tree, at string) []string {
	var out []string
	switch v := v.(type) {
	case []any:
		for _, e := range v {
			if out = misses(e, takes, all, at); len(out) > 0 {
				return out
			}
		}
	case map[string]any:
		takes, all := takes.For(v), all.For(v)
		for _, attr := range slices.Sorted(maps.Keys(all)) {
			here := strings.TrimPrefix(at+"."+attr, ".")
			switch n := takes[attr]; {
			case v[attr] == nil || all[attr].ReadOnly:
			case n == nil:
				out = append(out, here)
			default:
				out = append(out, misses(v[attr], n.Children, all[attr].Children, here)...)
			}
		}
	}
	return out
}

func (rt *ResourceType) namesIn(s *openapi3.Schema) names.Tree {
	return names.Of(s, rt.ObjectType, func(p *openapi3.SchemaRef, n *names.Name) {
		n.ReadOnly, n.Nullable = uschema.ReadOnly(p), p.Value.Nullable
	})
}

// body is what the request has to say to get v. inPath has the attributes that
// are in its path. They are only in the body too if it can't do without them.
func (w *write) body(v tftypes.Value, inPath []string) (map[string]any, error) {
	m, err := names.Object(v)
	if err != nil {
		return nil, err
	}
	return w.put(m, inPath), nil
}

func (w *write) put(m map[string]any, inPath []string) map[string]any {
	m = maps.Clone(m)
	for _, attr := range inPath {
		if n := w.takes[attr]; n == nil || !n.Required {
			delete(m, attr)
		}
	}
	return names.ToAPI(names.Settable(m, w.takes), w.takes).(map[string]any)
}

func (rt *ResourceType) inPath() []string { return resolveAttrNames(rt.PathParams, rt.PathParamAttr) }
