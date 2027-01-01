package dynserver

import (
	"fmt"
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
	// media is the type of the body.
	media string
	// merges is that the body is a JSON merge patch, where a null takes
	// something out, and partial that nothing in it is required.
	merges, partial bool
	azure           bool
}

// nameAll finds the names for the resource and for each of its requests.
func (rt *ResourceType) nameAll(doc *openapi3.T) {
	shown := rt.shown
	rt.states = words(shown, "properties", "provisioningState")
	made := resourcemap.RequestBodySchema(rt.CreateOperation)
	has := func() names.Tree { return rt.namesOf(shown, true) }
	rt.Names = names.Join(has(), rt.namesIn(made))
	rt.Create = &write{method: rt.CreateMethod, op: rt.CreateOperation, media: mediaOf(rt.CreateOperation), takes: rt.namesIn(made)}
	var updates []names.Tree
	if patch, put := rt.changes(doc); true {
		for _, w := range []*write{{method: "PATCH", op: patch}, {method: "PUT", op: put}} {
			body := resourcemap.RequestBodySchema(w.op)
			if !rt.usable(w.op) {
				continue
			}
			if w.method == "PUT" && rt.inKubernetes() && len(rt.Updates) > 0 {
				continue // it would take away what it doesn't say, see applied.go
			}
			w.azure = azure(doc)
			w.partial = w.op.Extensions["x-kubernetes-action"] == "patch"
			w.media = mediaOf(w.op)
			w.merges = w.method == "PATCH" && (w.azure || w.media == mergePatch)
			w.takes = rt.namesIn(body)
			for name, p := range propertiesOf(body) {
				// The create of a member takes the IDs of the roles, and the change
				// the roles themselves. The attribute has what the create takes.
				if q := propertiesOf(made)[name]; q != nil && kind(p.Value) != "" && kind(q.Value) != "" && kind(p.Value) != kind(q.Value) {
					delete(w.takes, uschema.ToSnakeCase(name))
				}
			}
			rt.Names = names.Join(rt.Names, w.takes)
			if w.partial && len(w.takes) == 0 {
				w.takes = rt.namesIn(made) // Kubernetes says of the body of a PATCH only that it is an object
			}
			rt.Updates = append(rt.Updates, w)
			updates = append(updates, w.takes)
		}
	}
	for _, takes := range append(updates, rt.Create.takes) {
		complete(takes, rt.Names)
	}
	if rt.Names == nil {
		rt.Names = names.Tree{}
	}
	settle(rt.Names, rt.Create.takes, updates)
	hide(rt.Names, has())
	rt.settlePath()
	rt.byOwner(doc)
}

// usable says whether a change can be said with an operation: there is one, it
// takes one thing and not a list of them, and what it requires is something
// that a create takes or a read shows, and is the same kind of value there. A
// PATCH for SCIM requires a list of what to do, and nobody knows that later.
func (rt *ResourceType) usable(op *openapi3.Operation) bool {
	body := resourcemap.RequestBodySchema(op)
	if body == nil || resourcemap.TakesList(op) {
		return false
	}
	o := uschema.Object(body)
	if o == nil {
		return true
	}
	made, shown := propertiesOf(resourcemap.RequestBodySchema(rt.CreateOperation)), propertiesOf(rt.shown)
	for _, name := range o.Required {
		p := o.Properties[name]
		if p == nil || uschema.ReadOnly(p) {
			continue
		}
		known := false
		for _, from := range []openapi3.Schemas{made, shown} {
			if from[name] != nil {
				a, b := kind(from[name].Value), kind(p.Value)
				known = known || a == "" || b == "" || a == b
			}
		}
		if !known {
			return false
		}
	}
	return true
}

const (
	plainJSON  = "application/json"
	mergePatch = "application/merge-patch+json"
)

// mediaOf is the type for the body of an operation. If a PATCH takes a merge
// patch among others, that is the one: it says what a null means.
//
// The published snapshot of Kubernetes has "*/*" for every body. A server there
// takes no application/json in a PATCH. It takes a merge patch for the built-in
// types and for custom ones, and a strategic merge patch only for the first:
// https://kubernetes.io/docs/reference/using-api/api-concepts/#patch-and-apply
func mediaOf(op *openapi3.Operation) string {
	if op == nil || op.RequestBody == nil || op.RequestBody.Value == nil {
		return plainJSON
	}
	takes := op.RequestBody.Value.Content
	switch {
	case takes[mergePatch] != nil || op.Extensions["x-kubernetes-action"] == "patch":
		return mergePatch
	case takes[plainJSON] != nil:
		return plainJSON
	}
	for _, media := range slices.Sorted(maps.Keys(takes)) {
		if strings.HasSuffix(media, "+json") || media == "text/json" {
			return media
		}
	}
	return plainJSON
}

// words are the values that a schema has for the property at a path.
func words(s *openapi3.Schema, path ...string) []string {
	for _, name := range path {
		if s = property(s, name); s == nil {
			return nil
		}
	}
	var out []string
	for _, v := range s.Enum {
		out = append(out, fmt.Sprint(v))
	}
	for _, ref := range slices.Concat(s.AllOf, s.AnyOf) { // the kinds of a thing can have different ones
		if ref.Value != nil {
			out = append(out, words(ref.Value)...)
		}
	}
	return out
}

func property(s *openapi3.Schema, name string) *openapi3.Schema {
	if o := uschema.Object(s); o != nil && o.Properties[name] != nil {
		return o.Properties[name].Value
	}
	return nil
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
		if one := all[attr]; one != nil && len(n.Children) == 0 && !n.Told {
			n.Children = one.Children
		} else if one != nil {
			complete(n.Children, one.Children)
		}
	}
}

// settle says who sets each property, whether a change can touch it, and
// whether the API shows it.
//
// Only the API sets what no request takes. An answer can call a property
// read-only that a request with a schema of its own requires, as for the user
// name in a credential of Azure Automation.
//
// Fixed at creation is what a mark says so of, and what the create takes and no
// change does. So a type with nothing to change it is fixed as a whole.
//
// The marks of a create and of a change are about one property. The size of an
// elastic SAN is there for create and read in the one, and for update in the
// other. That is no value that the API hides, and none that is fixed.
func settle(all, made names.Tree, updates []names.Tree) {
	for attr, n := range all {
		var in []names.Tree
		sets, changes, secret, when := false, false, false, map[string]bool{}
		takes := func(from names.Tree) *names.Name {
			t := from[attr]
			if t == nil || t.ReadOnly {
				return nil
			}
			sets = true
			n.WriteOnly, n.CreateOnly = n.WriteOnly || t.WriteOnly, n.CreateOnly || t.CreateOnly
			secret = secret || t.WriteOnly && (len(t.When) == 0 || slices.Contains(t.When, "read"))
			for _, word := range t.When {
				when[word] = true
			}
			return t
		}
		var inMade names.Tree
		if t := takes(made); t != nil {
			inMade = t.Children
		}
		for _, u := range updates {
			if t := takes(u); t != nil {
				changes, in = true, append(in, t.Children)
			}
		}
		n.ReadOnly = !sets
		n.WriteOnly = n.WriteOnly && sets && (secret || !when["read"])
		n.Masked = n.WriteOnly
		n.CreateOnly = sets && (n.CreateOnly && !when["update"] || !changes)
		if sets {
			settle(n.Children, inMade, in)
		}
	}
}

// hide marks what a request takes and the answer to a read doesn't have, as for
// the password of a certificate in Azure or the value of a secret in GitHub. The
// spec has no mark on it, and only says what is in the answer. If the two have
// nothing in common, the answer has the thing somewhere else in it. If the spec
// says nothing of what is in the answer, as for a file in GitHub, what was sent
// is kept until an answer has it.
func hide(all, shown names.Tree) {
	if len(shown) == 0 {
		hideIn(all, shown)
		return
	}
	for attr, n := range all {
		if !n.ReadOnly && shown[attr] != nil {
			hideIn(all, shown)
			return
		}
	}
}

func hideIn(all, shown names.Tree) {
	for attr, n := range all {
		if one := shown[attr]; one == nil {
			n.WriteOnly = !n.ReadOnly
		} else if one.Told || len(one.Children) > 0 { // an object, or a list of them
			hideIn(n.Children, one.Children)
		}
	}
}

// settlePath does the same for what a path says of a thing: where it is. If no
// change can take it, a new value is another thing. Without this the state would
// have the new value, and the thing would be where it was.
func (rt *ResourceType) settlePath() {
	owned := map[string]bool{}
	for _, a := range rt.Schema.Block.Attributes {
		owned[a.Name] = a.Computed && !a.Optional
	}
	if g := rt.given; g != nil {
		if rt.Names[g.attr] == nil {
			rt.Names[g.attr] = &names.Name{}
		}
		rt.Names[g.attr].ReadOnly = true
	}
	for _, attr := range rt.onlyPath() {
		if owned[attr] || slices.ContainsFunc(rt.Updates, func(w *write) bool { return w.takes[attr] != nil && !w.takes[attr].ReadOnly }) {
			continue
		}
		if rt.Names[attr] == nil {
			rt.Names[attr] = &names.Name{}
		}
		rt.Names[attr].ReadOnly, rt.Names[attr].CreateOnly = false, true
	}
	rt.settleOwn()
	rt.settleStands()
}

// lost is what the user wrote and a create can't say. It would be reported as
// made, and it isn't.
func (rt *ResourceType) lost(planned tftypes.Value, w *write) []string {
	m, err := names.Object(planned)
	if err != nil {
		return nil // the body says so
	}
	for _, attr := range carryForwardFields(rt) {
		delete(m, attr)
	}
	return misses(m, w.takes, rt.Names, "")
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

// namesIn are the names in a request.
func (rt *ResourceType) namesIn(s *openapi3.Schema) names.Tree { return rt.namesOf(s, false) }

func (rt *ResourceType) namesOf(s *openapi3.Schema, answer bool) names.Tree {
	return names.Of(s, rt.ObjectType, answer, func(p *openapi3.SchemaRef, n *names.Name) {
		n.ReadOnly, n.CreateOnly, n.WriteOnly = uschema.ReadOnly(p), uschema.Fixed(p), uschema.Hidden(p)
		n.When, n.Nullable = uschema.Mutability(p), p.Value.Nullable
		if only := uschema.Said(p.Value).Enum; len(only) == 1 {
			n.Only, _ = only[0].(string)
		}
		names.EachProperty(p.Value, func(string, *openapi3.SchemaRef) { n.Told = true })
		if p.Value.Items != nil {
			names.EachProperty(p.Value.Items.Value, func(string, *openapi3.SchemaRef) { n.Told = true })
		}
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
	return w.settable(names.ToAPI(names.Settable(m, w.takes), w.takes).(map[string]any))
}

func (w *write) settable(body map[string]any) map[string]any {
	return uschema.Settable(body, resourcemap.RequestBodySchema(w.op)).(map[string]any)
}

// inPath are the attributes with the parameters of the path that it is read at.
func (rt *ResourceType) inPath() []string { return resolveAttrNames(rt.PathParams, rt.PathParamAttr) }

// onlyPath are the attributes that are there for the paths of the read and the
// create. One that the thing has itself under another name isn't one of them.
func (rt *ResourceType) onlyPath() []string {
	return slices.DeleteFunc(slices.Concat(rt.inPath(), resolveAttrNames(rt.CreatePathParams, rt.CreatePathParamAttr)), func(attr string) bool {
		return rt.isOwn(attr) || rt.inBoth(attr)
	})
}
