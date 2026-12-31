package dynserver

import (
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/ubiquex/ubx-provider-dynamic/internal/resourcemap"
	uschema "github.com/ubiquex/ubx-provider-dynamic/internal/schema"
)

// An API can have one ID under two names: a repository is read at
// /repos/{owner}/{repo} and created with a name, and a config map is read at
// /namespaces/{namespace}/configmaps/{name} and created with a metadata.name and
// a metadata.namespace. The user writes it once, where the thing itself has it,
// and the address is made from that. So there is no attribute for the parameter.

// ownNames finds the parameters that the body of a create has too, and makes the
// attributes that they are in required. That is the ID that the user gives, and
// a parent if it is beside the ID under the name of the parameter. The names are
// those of the attributes, with a dot before one that is inside another.
func (rt *ResourceType) ownNames(attrs []*tfprotov6.SchemaAttribute) {
	if len(rt.asWritten) == 0 {
		return
	}
	last := len(rt.PathParams) - 1
	body, beside := resourcemap.RequestBodySchema(rt.CreateOperation), rt.asWritten[:len(rt.asWritten)-1]
	rt.own = map[string]string{}
	for i, param := range rt.PathParams {
		at := append(slices.Clone(beside), param)
		if i == last {
			at = rt.asWritten
		} else if p, _ := taken(body, at); p == nil || uschema.ReadOnly(p) {
			continue
		}
		path := make([]string, len(at))
		for j, name := range at {
			path[j] = uschema.ToSnakeCase(name)
		}
		if len(path) == 1 && slices.Contains(slices.Concat(rt.PathParams, rt.CreatePathParams), path[0]) {
			continue // it has one name, or that is the one of a parent
		}
		if require(attrs, path) {
			rt.own[param] = strings.Join(path, ".")
		}
	}
}

// require makes the attribute at a path one that can't be left out, and
// everything that it is in.
func require(attrs []*tfprotov6.SchemaAttribute, path []string) bool {
	return alter(attrs, path, func(a *tfprotov6.SchemaAttribute) bool {
		if a.Name == path[len(path)-1] && a.NestedType != nil || a.NestedType == nil && (a.Type == nil || !a.Type.Is(tftypes.String) && !a.Type.Is(tftypes.Number)) {
			return false
		}
		a.Required, a.Optional, a.Computed = true, false, false
		return true
	}, true)
}

// alter does something to the attribute at a path, and with above to everything
// that it is in too. Two attributes can have the same description of what is in
// them, like the metadata of a deployment and the one of its pods, so this
// changes copies.
func alter(attrs []*tfprotov6.SchemaAttribute, path []string, do func(*tfprotov6.SchemaAttribute) bool, above ...bool) bool {
	i := slices.IndexFunc(attrs, func(a *tfprotov6.SchemaAttribute) bool { return a.Name == path[0] })
	if i < 0 {
		return false
	}
	a := *attrs[i]
	if len(path) > 1 {
		if a.NestedType == nil || a.NestedType.Nesting != tfprotov6.SchemaObjectNestingModeSingle {
			return false
		}
		in := *a.NestedType
		in.Attributes = slices.Clone(in.Attributes)
		if !alter(in.Attributes, path[1:], do, above...) {
			return false
		}
		a.NestedType = &in
	}
	if (len(path) == 1 || len(above) > 0) && !do(&a) {
		return false
	}
	attrs[i] = &a
	return true
}

// others are the parameters that need an attribute of their own.
func (rt *ResourceType) others(params []string) []string {
	return slices.DeleteFunc(slices.Clone(params), func(p string) bool { return rt.own[p] != "" })
}

// withOwn adds the parameters that the thing itself has to where the others are.
func (rt *ResourceType) withOwn(attrFor map[string]string, params []string) map[string]string {
	for _, p := range params {
		if rt.own[p] != "" {
			attrFor[p] = rt.own[p]
		}
	}
	return attrFor
}

// isOwn is that the body has this attribute, and the address is made from it.
func (rt *ResourceType) isOwn(attr string) bool {
	for _, a := range rt.own {
		if a == attr {
			return true
		}
	}
	return false
}

// settleOwn says whether a change can give the thing another ID. A new name in
// the body of a change is what the thing is called after it, like that of a
// repository. An ID there is only the one that the thing has, and Kubernetes says
// of the name of a thing that it cannot be updated.
func (rt *ResourceType) settleOwn() {
	for param, attr := range rt.own {
		path := strings.Split(attr, ".")
		n := at(rt.Names, path)
		if n == nil {
			continue
		}
		changes := slices.ContainsFunc(rt.Updates, func(w *write) bool {
			t := at(w.takes, path)
			return t != nil && !t.ReadOnly
		})
		n.ReadOnly, n.CreateOnly = false, !changes || isID(wordsOf(path[len(path)-1])) || rt.neverChanges(param)
	}
}

func (rt *ResourceType) neverChanges(param string) bool {
	path := rt.asWritten
	if param != rt.PathParams[len(rt.PathParams)-1] {
		path = append(slices.Clone(path[:len(path)-1]), param)
	}
	p, _ := taken(resourcemap.RequestBodySchema(rt.CreateOperation), path)
	return p != nil && strings.Contains(p.Value.Description, "Cannot be updated")
}

// attrAt is the value of an attribute, which can be inside another one.
func attrAt(state map[string]tftypes.Value, attr string) (tftypes.Value, bool) {
	name, in, inside := strings.Cut(attr, ".")
	v, ok := state[name]
	if !ok || !inside {
		return v, ok
	}
	var m map[string]tftypes.Value
	if !v.IsKnown() || v.IsNull() || v.As(&m) != nil {
		return tftypes.Value{}, false
	}
	return attrAt(m, in)
}

// keepOwn gives an answer the ID that it doesn't show. One that it shows is what
// the thing is called now.
func (rt *ResourceType) keepOwn(fresh, prior tftypes.Value) (tftypes.Value, error) {
	var is, was map[string]tftypes.Value
	if len(rt.own) == 0 {
		return fresh, nil
	}
	if err := fresh.As(&is); err != nil {
		return fresh, err
	}
	if err := prior.As(&was); err != nil {
		return fresh, err
	}
	for _, attr := range rt.own {
		if v, ok := attrAt(was, attr); ok && !v.IsNull() {
			fill(is, strings.Split(attr, "."), v)
		}
	}
	return tftypes.NewValue(fresh.Type(), is), nil
}

// fill sets an attribute that has no value.
func fill(state map[string]tftypes.Value, path []string, v tftypes.Value) {
	now, ok := state[path[0]]
	if !ok || !now.IsKnown() {
		return
	}
	if len(path) == 1 {
		if now.IsNull() {
			state[path[0]] = v
		}
		return
	}
	object, ok := now.Type().(tftypes.Object)
	if !ok {
		return
	}
	in := map[string]tftypes.Value{}
	if now.IsNull() {
		for name, t := range object.AttributeTypes {
			in[name] = tftypes.NewValue(t, nil)
		}
	} else if now.As(&in) != nil {
		return
	}
	fill(in, path[1:], v)
	state[path[0]] = tftypes.NewValue(object, in)
}
