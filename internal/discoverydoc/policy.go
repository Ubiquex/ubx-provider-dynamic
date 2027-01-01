package discoverydoc

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"

	"github.com/ubiquex/ubx-provider-dynamic/internal/typename"
)

// Who may do what with a thing of Google is a policy on the thing. It is always
// there, and nobody creates or deletes one. It is read whole and written whole.
// https://cloud.google.com/iam/docs/policies
//
// So the translation has one path more for each thing with such a policy, which is
// where it is read. Its GET and its PUT are the read and the write of the policy,
// and Own.Policy says what they look like. One member with one role is a resource,
// and internal/dynserver/member.go makes it of these two.

// Policy is how the policy of a thing is read and written.
type Policy struct {
	// Of is the path of the thing. There need not be a type for it: nobody makes an
	// organization.
	Of string

	// Whole is that Of ends in a parameter that is the whole path of the thing.
	Whole bool

	// Query and Body are where the read takes the version of the policy, in the
	// query or in the body. Without it the conditions of others aren't in the answer,
	// and a write of that answer takes them away.
	Query string
	Body  []string

	// Conditions is that a binding can have a condition, and that a read can ask for it.
	Conditions bool

	// In is the property of the body of a write that has the policy, or "" if the
	// body is the policy itself.
	In string
}

// Policies has the path of each policy in a document, in order.
func Policies(doc *openapi3.T) []string {
	if At(doc) == "" {
		return nil
	}
	var out []string
	for path, item := range doc.Paths.Map() {
		if OwnOf(item.Get).Policy != nil {
			out = append(out, path)
		}
	}
	slices.Sort(out)
	return out
}

// policies adds the policies. The things are in the document already, and the
// parameters have their names.
func (x *translation) policies(resources map[string]*rawResource) error {
	things := map[string]string{} // address -> path
	for path := range x.out.Paths.Map() {
		things[typename.Address(path)] = path
	}
	var find func(map[string]*rawResource) error
	find = func(in map[string]*rawResource) error {
		for _, name := range sortedKeys(in) {
			if in[name] == nil {
				continue
			}
			if get, set := in[name].Methods["getIamPolicy"], in[name].Methods["setIamPolicy"]; get != nil && set != nil {
				if err := x.policy(get, set, things); err != nil {
					return fmt.Errorf("the policy of %s: %w", name, err)
				}
			}
			if err := find(in[name].Resources); err != nil {
				return err
			}
		}
		return nil
	}
	return find(resources)
}

func (x *translation) policy(get, set *rawMethod, things map[string]string) error {
	path := pathOf(get)
	p := &Policy{}
	for _, end := range []string{":getIamPolicy", "/getIamPolicy", "/iam"} {
		if of, ok := strings.CutSuffix(path, end); ok {
			p.Of = called(of, things)
			p.Whole = strings.Count(p.Of, "/") == 2 && strings.HasSuffix(p.Of, "/{resource}")
			path = p.Of + end
			break
		}
	}
	if p.Of == "" {
		return fmt.Errorf("it is read at %s, and nobody knows what has it", path)
	}
	for name := range get.Parameters {
		if strings.HasSuffix(strings.ToLower(name), "requestedpolicyversion") {
			p.Query = name
		}
	}
	if get.Request != nil {
		options := x.doc.Schemas[get.Request.Ref]
		if options == nil || options.Properties["options"] == nil || x.doc.Schemas[options.Properties["options"].Ref] == nil {
			return fmt.Errorf("the read takes a %s, and that has no options", get.Request.Ref)
		}
		if x.doc.Schemas[options.Properties["options"].Ref].Properties["requestedPolicyVersion"] != nil {
			p.Body = []string{"options", "requestedPolicyVersion"}
		}
	}
	is := x.doc.Schemas[refOf(get.Response)]
	if is == nil || set.Request == nil || is.Properties["bindings"] == nil || is.Properties["bindings"].Items == nil {
		return fmt.Errorf("the document doesn't say what a policy is")
	}
	binding := is.Properties["bindings"].Items // storage says there what it is
	if binding.Ref != "" {
		binding = x.doc.Schemas[binding.Ref]
	}
	p.Conditions = (p.Query != "" || len(p.Body) > 0) && binding != nil && binding.Properties["condition"] != nil
	if set.Request.Ref != get.Response.Ref {
		takes := x.doc.Schemas[set.Request.Ref]
		for _, name := range slices.Sorted(maps.Keys(takes.Properties)) {
			if takes.Properties[name].Ref == get.Response.Ref {
				p.In = name
			}
		}
		if p.In == "" {
			return fmt.Errorf("the write takes a %s, and no %s is in that", set.Request.Ref, get.Response.Ref)
		}
	}
	if x.out.Paths.Value(path) != nil {
		return fmt.Errorf("two methods read %s", path)
	}
	item := &openapi3.PathItem{Get: x.operation(get, "GET", path), Put: x.operation(set, "PUT", path)}
	OwnOf(item.Get).Policy = p
	x.out.Paths.Set(path, item)
	return nil
}

func refOf(r *rawRef) string {
	if r == nil {
		return ""
	}
	return r.Ref
}

// called is the path of a thing with the names that its type has for the
// parameters. Where there is no type, compute calls every thing {resource}, and the
// collection in front says what it is. IAP has one address for whatever it protects,
// v1/{resource}.
func called(of string, things map[string]string) string {
	if thing := things[typename.Address(of)]; thing != "" {
		return thing
	}
	parts := strings.Split(of, "/")
	last := len(parts) - 1
	if parts[last] == "{resource}" && typename.Version(of) != parts[last-1] {
		parts[last] = "{" + strings.Join(typename.Words(parts[last-1]), "_") + "}"
	}
	return strings.Join(parts, "/")
}
