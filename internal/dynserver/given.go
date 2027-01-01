package dynserver

import (
	"encoding/json"
	"fmt"
	"maps"
	"math/big"
	"slices"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/ubiquex/ubx-provider-dynamic/internal/discoverydoc"
	"github.com/ubiquex/ubx-provider-dynamic/internal/resourcemap"
	uschema "github.com/ubiquex/ubx-provider-dynamic/internal/schema"
)

// giver says who gives a new thing its ID, which is the last parameter of the
// path that it is read at.
type giver string

const (
	byUser giver = "user"
	byAPI  giver = "api"
	// unsaid: the API gives it, and the spec doesn't say where the answer has it.
	unsaid giver = "unsaid"
)

// The rule for who gives the ID. A spec has no word for it.
//
//   - The user does, if it is in the path of the create, or if the create takes
//     it: the body requires a property with the name of the parameter, or it has
//     the one that the answer shows it in. An ID isn't one of those unless the
//     body requires it, because an API that makes IDs gives one if there is none.
//   - Otherwise the API does, and the answer to the create has it.
//
// The property of the answer that has it is the one with the name of the
// parameter ({hook_id} is hook_id), then with the end of that name ({hook_id} is
// id, {issue_number} is number, {team_slug} is slug), then any ID, then the
// name, unless the parameter is a key. It can be in the thing itself, in its data,
// its metadata or its attributes. If the parameter is a number, it isn't a text.
//
// If nothing in the spec says where it is, the user has to write it, as before.
//
// internal/standin has a rule of its own for this, from the documentation of
// the APIs. TestWhoGivesTheID in internal/circle compares the two for every
// type, and somebody has looked at each one where they differ.
//
// at is where the answer has it, or where the body has the one of the user.
func whoGives(doc *openapi3.T, res resourcemap.Resource) (who giver, at []string) {
	if len(res.PathParams) == 0 {
		return byUser, nil
	}
	param := res.PathParams[len(res.PathParams)-1]
	if own := discoverydoc.OwnOf(res.CreateOperation); own.Gives != "" {
		return giver(own.Gives), own.At
	}
	if slices.Contains(res.CreatePathParams, param) || samePlace(res.CreatePath, res.ReadPath) {
		return byUser, nil
	}
	body := resourcemap.RequestBodySchema(res.CreateOperation)
	_, made := resourcemap.ResponseSchema(res.CreateOperation)
	_, shown := resourcemap.ResponseSchema(res.ReadOperation)
	kind := kindOf(doc, res, param)

	at = find(made, body, param, kind)
	if isID(wordsOf(param)) && len(at) > 0 && at[len(at)-1] == "name" {
		// Some schemas forget the ID in the answer to a create, and the one of the
		// read has it.
		if in := find(shown, body, param, kind); in != nil && in[len(in)-1] != "name" {
			at = in
		}
	}
	where := at
	if at == nil {
		where = find(shown, body, param, kind)
	}
	if at == nil && len(propertiesOf(made)) == 0 && (made != nil || !isID(wordsOf(param))) {
		at = where // the spec says nothing about the answer to the create
	}
	if own := written(body, param); own != "" && slices.Contains(uschema.Object(body).Required, own) {
		return byUser, []string{own}
	}
	// Datadog has it in the attributes of the data, and an ID in the answer that
	// no read asks for: a policy is read by the inbound that somebody gave it.
	in := []string{"data", "attributes"}
	if p, required := taken(body, in); p != nil && required && !isID(wordsOf(param)) {
		if own := written(p.Value, param); own != "" && slices.Contains(uschema.Object(p.Value).Required, own) {
			return byUser, append(in, own)
		}
	}
	if where != nil {
		in := where
		for _, h := range [][]string{wrapper(shown, body), wrapper(made, body)} {
			if n := len(h); n > 0 && len(in) > n && slices.Equal(in[:n], h) && propertiesOf(body)[h[0]] == nil {
				in = in[n:]
				break
			}
		}
		if p, required := taken(body, in); p != nil && !uschema.ReadOnly(p) && (required || !isID(wordsOf(in[len(in)-1]))) {
			return byUser, in
		}
	} else if found := find(body, body, param, kind); found != nil {
		if p, required := taken(body, found); !uschema.ReadOnly(p) && (required || !isID(wordsOf(found[len(found)-1]))) {
			return byUser, found
		}
	}
	if at == nil {
		// The ID that Datadog wants in the data of a request can be a name.
		id := []string{"data", "id"}
		if p, required := taken(body, id); p != nil && required && isPlain(p) && !uschema.ReadOnly(p) {
			return byUser, id
		}
		return unsaid, nil
	}
	return byAPI, at
}

// written is the property of a request with this name, however it is written.
func written(s *openapi3.Schema, name string) string {
	want := strings.Join(wordsOf(name), "")
	for n, p := range propertiesOf(s) {
		if strings.Join(wordsOf(n), "") == want && isPlain(p) && !uschema.ReadOnly(p) {
			return n
		}
	}
	return ""
}

// taken is the property of a body at a path, and whether the body can't do
// without it.
func taken(body *openapi3.Schema, path []string) (p *openapi3.SchemaRef, required bool) {
	required = true
	for _, name := range path {
		var o *openapi3.Schema
		if body != nil {
			o = uschema.Object(body)
		}
		if o == nil || o.Properties[name] == nil {
			return nil, false
		}
		p, required = o.Properties[name], required && slices.Contains(o.Required, name)
		body = p.Value
	}
	return p, required
}

// find is where an answer has the value of a parameter.
func find(answer, body *openapi3.Schema, param, kind string) []string {
	if answer == nil {
		return nil
	}
	type found struct {
		rank int
		path []string
	}
	var best *found
	look := func(props openapi3.Schemas, deep int, at ...string) {
		for name, p := range props {
			rank := means(wordsOf(name), wordsOf(param))
			if rank < 0 || !isPlain(p) {
				continue
			}
			if rank > 0 {
				rank += 100 * deep // the thing's own ID is a better one than an ID in it
			}
			if kind == "integer" && uschema.Said(p.Value).Type.Is("string") {
				rank += 1000 // GitHub's {gpg_key_id} is the number in id, and not the text in key_id
			}
			path := append(slices.Clone(at), name)
			if best == nil || rank < best.rank || rank == best.rank && strings.Join(path, ".") < strings.Join(best.path, ".") {
				best = &found{rank, path}
			}
		}
	}
	var at []string
	thing := propertiesOf(answer)
	for in := answer; ; {
		h := holder(in, body)
		if h == "" {
			break
		}
		in = propertiesOf(in)[h].Value
		at, thing = append(at, h), ofOne(in)
	}
	look(thing, 0, at...)
	for _, path := range [][]string{{"data"}, {"metadata"}, {"attributes"}, {"data", "attributes"}} {
		in := thing
		for _, name := range path {
			if in[name] == nil {
				in = nil
				break
			}
			in = ofOne(in[name].Value)
		}
		look(in, len(path), append(slices.Clone(at), path...)...)
	}
	if best != nil {
		return best.path
	}
	if made := propertiesOf(answer); len(at) == 0 && isID(wordsOf(param)) && saysWhetherItWorked(answer) && isPlain(made["result"]) {
		return []string{"result"} // the answer is the ID and nothing else
	}
	return nil
}

// ofOne are the properties of an object, or of what a list is of: a create can
// answer with a list of the one thing that it made.
func ofOne(s *openapi3.Schema) openapi3.Schemas {
	if list := uschema.Said(s); list.Type.Is("array") && list.Items != nil {
		s = list.Items.Value
	}
	return propertiesOf(s)
}

// means says how well the name of a property fits the one of a parameter, 0 is
// best and -1 not at all.
func means(name, param []string) int {
	whole, last := strings.Join(name, ""), param[len(param)-1]
	for i := range param {
		if whole != strings.Join(param[i:], "") {
			continue
		}
		if part := i > 0 && i < len(param)-1; part && isID(param) {
			return len(param) + i // {share_resource_id} is the id of the answer, and its resource_id is what is shared
		}
		return i
	}
	const (
		alike = 10 // after any end of the name
		other = 20
	)
	id := slices.Index(ids, whole)
	switch {
	case isID(param) && id >= 0:
		return alike + id
	case isID(param) && whole == "tag": // what Cloudflare calls some IDs
		return alike + len(ids)
	case isID(param) && len(param) > 1 && whole == strings.Join(param[:len(param)-1], ""), // {account_identifier} is account
		strings.HasPrefix(last, "ip") && whole == "ip",                  // {reserved_ipv6}
		last == "username" && whole == "login",                          // of GitHub
		whole == last+"name" || whole == strings.Join(param, "")+"name": // {dispatch_namespace} is namespace_name
		return alike + len(ids)
	case whole == "name" && last != "key" && !isID(param): // {repo} is the name of a repository, which has an id too
		return alike + len(ids) + 1
	case id >= 0 && last != "name": // and {cni} an id
		return other + id
	case whole == "name" && last != "key": // {key} is what the answer calls hash in Datadog's v1, and nothing says so
		return other + len(ids)
	}
	return -1
}

var ids = []string{"id", "uuid", "uid", "guid", "identifier"}

// isID is that a name is one of something that an API makes up.
func isID(words []string) bool {
	last := words[len(words)-1]
	return slices.Contains(ids, last) || last == "number" || last == "sha" || last == "token"
}

// kindOf is whether a parameter of the path is a number or a text, or "" if the
// spec doesn't say.
func kindOf(doc *openapi3.T, res resourcemap.Resource, param string) string {
	refs := slices.Clone(res.ReadOperation.Parameters)
	if res.CreateOperation != nil {
		refs = append(refs, res.CreateOperation.Parameters...)
	}
	for _, path := range []string{res.ReadPath, res.CreatePath} {
		if item := doc.Paths.Value(path); item != nil {
			refs = append(refs, item.Parameters...)
		}
	}
	for _, ref := range refs {
		if p := ref.Value; p != nil && p.In == openapi3.ParameterInPath && p.Name == param && p.Schema != nil && p.Schema.Value != nil {
			for _, kind := range []string{"integer", "string"} {
				if uschema.Said(p.Schema.Value).Type.Is(kind) {
					return kind
				}
			}
		}
	}
	return ""
}

// samePlace is that two paths are the same but for the names of parameters.
func samePlace(a, b string) bool {
	return slices.EqualFunc(strings.Split(a, "/"), strings.Split(b, "/"), func(a, b string) bool {
		return strings.EqualFold(a, b) || strings.HasPrefix(a, "{") && strings.HasPrefix(b, "{")
	})
}

// given is the ID that the API gives a new thing.
type given struct {
	param, attr string
	// at is where the answer to the create has it.
	at []string
}

// giveID makes the attribute for the ID one that only the API sets, if the API
// gives it.
func (rt *ResourceType) giveID(attrs []*tfprotov6.SchemaAttribute) {
	if rt.who != byAPI {
		return
	}
	rt.given = &given{param: rt.PathParams[len(rt.PathParams)-1], attr: rt.inPath()[len(rt.PathParams)-1], at: rt.whoAt}
	for _, a := range attrs {
		if a.Name == rt.given.attr {
			a.Required, a.Optional, a.Computed = false, false, true
			if strings.HasPrefix(a.Description, "path parameter") {
				a.Description = "the ID, which the API gives when it is created: " + strings.Join(rt.whoAt, ".") + " in its answer"
			}
		}
	}
	// A change can have it in its body too. It is the same ID there.
	at := rt.whoAt
	for _, op := range []*openapi3.Operation{rt.CreateOperation, rt.ReadOperation} {
		if in := rt.places[op].in; len(in) > 0 && len(at) > len(in) && slices.Equal(at[:len(in)], in) {
			at = at[len(in):]
			break
		}
	}
	if p, _ := taken(resourcemap.RequestBodySchema(rt.CreateOperation), at); p != nil {
		return
	}
	for i, name := range at {
		k := slices.IndexFunc(attrs, func(a *tfprotov6.SchemaAttribute) bool { return a.Name == uschema.ToSnakeCase(name) })
		if k < 0 {
			return
		}
		if i == len(at)-1 {
			attrs[k].Required, attrs[k].Optional, attrs[k].Computed = false, false, true
		} else if attrs[k].NestedType != nil {
			attrs = attrs[k].NestedType.Attributes
		}
	}
}

// IdentityAttrs are the attributes that one of this type is found with, for
// identity.json: what has the parameters of the path that it is read at. ubx
// takes a dot for "inside an object", and records an object with only that in it,
// so a thing of Kubernetes is found by metadata.name and metadata.namespace.
func (rt *ResourceType) IdentityAttrs() []string {
	if rt.policy() != nil {
		return rt.memberIdentity()
	}
	var out []string
	for _, attr := range append(rt.Address(), rt.findsToo()...) {
		if !slices.Contains(out, attr) {
			out = append(out, attr)
		}
	}
	return out
}

// Address are the attributes that the address is made from, with a dot before
// one that is inside another.
func (rt *ResourceType) Address() []string { return rt.inPath() }

// WhoGivesTheID is the rule above for this type, for comparing it with another one.
func (rt *ResourceType) WhoGivesTheID() (who string, at []string) {
	return string(rt.who), rt.whoAt
}

// from is the ID in an answer, or "". A list has to have one thing in it.
func (g *given) from(rt *ResourceType, body any) string {
	for _, name := range g.at {
		if list, _ := body.([]any); len(list) == 1 {
			body = list[0]
		}
		m, _ := body.(map[string]any)
		body = m[name]
	}
	if list, _ := body.([]any); len(list) == 1 {
		body = list[0]
	}
	switch v := body.(type) {
	case json.Number:
		return v.String()
	case string:
		if id := lastOf(rt, v); id != "" {
			return id
		}
		// The id of Azure is the whole path of the thing.
		parts, read := strings.Split(strings.Trim(v, "/"), "/"), strings.Split(strings.Trim(rt.ReadPath, "/"), "/")
		if len(parts) > 1 && len(parts) == len(read) && slices.EqualFunc(parts, read, func(is, of string) bool { return strings.HasPrefix(of, "{") || strings.EqualFold(is, of) }) {
			return parts[len(parts)-1]
		}
		return v
	}
	return ""
}

// put is a state with the ID in it.
func (g *given) put(state tftypes.Value, id string) (tftypes.Value, error) {
	var m map[string]tftypes.Value
	if err := state.As(&m); err != nil {
		return state, err
	}
	m = maps.Clone(m)
	if m[g.attr].Type().Is(tftypes.Number) {
		n, _, err := big.ParseFloat(id, 10, 512, big.ToNearestEven)
		if err != nil {
			return state, fmt.Errorf("the API gave the ID %q, and it is to be a number", id)
		}
		m[g.attr] = tftypes.NewValue(tftypes.Number, n)
	} else {
		m[g.attr] = tftypes.NewValue(tftypes.String, id)
	}
	return tftypes.NewValue(state.Type(), m), nil
}

// sent is the ID that a create has in its body, or "".
func (rt *ResourceType) sent(planned tftypes.Value) string {
	body, err := rt.Create.body(planned, nil)
	if err != nil {
		return ""
	}
	for i := range min(2, len(rt.given.at)) { // the request can be without the wrapper
		if id := (&given{at: rt.given.at[i:]}).from(rt, body); id != "" {
			return id
		}
	}
	return ""
}

// written refuses a create that has the ID already.
func (g *given) written(planned tftypes.Value) error {
	var m map[string]tftypes.Value
	if err := planned.As(&m); err != nil {
		return err
	}
	if v := m[g.attr]; v.IsKnown() && !v.IsNull() {
		return fmt.Errorf("%s can't be set, because the API gives it when the thing is created. Nothing was sent. To take over one that is there, adopt it", g.attr)
	}
	return nil
}

// lostID is that the API made something and nobody knows its ID. It is an error
// and no diagnostic: what is there has to be looked for, and a second create
// would make a second one. The names are in it and not the values, because the
// answer to a create can have a key that is shown once.
func (rt *ResourceType) lostID(a answer) error {
	had := "nothing"
	if names := namesOf(a.body, 2); names != "" {
		had = names
	} else if a.body != nil {
		had = "something without names"
	}
	return fmt.Errorf("the API made a %s with %s %s, and its ID isn't in the answer. It was to be at %s, and the answer has %s. "+
		"So it is there, and ubx doesn't know it. Look for it at the API, and adopt it by its %s or delete it",
		rt.TypeName, rt.CreateMethod, rt.CreatePath, strings.Join(rt.given.at, "."), had, rt.given.attr)
}

// unread is that the API made something and the provider can't read what it
// answers. ubx has no state for it then, so the text says how to find it.
func (rt *ResourceType) unread(state tftypes.Value, err error) error {
	found := ""
	if params, err := rt.whereIs(state); err == nil {
		if path, err := rt.address(rt.ReadPath, rt.ReadOperation, params); err == nil {
			found = " It is at " + path + "."
		}
	}
	return fmt.Errorf("the API made a %s, and ubx can't read the answer.%s Look for it at the API, and delete it if nothing else needs it. %w", rt.TypeName, found, err)
}

// namesOf are the names in an answer, as in result{name, type}, success.
func namesOf(v any, deep int) string {
	if list, _ := v.([]any); len(list) > 0 {
		return namesOf(list[0], deep)
	}
	m, _ := v.(map[string]any)
	var out []string
	for _, name := range slices.Sorted(maps.Keys(m)) {
		if in := namesOf(m[name], deep-1); deep > 1 && in != "" {
			name += "{" + in + "}"
		}
		out = append(out, name)
	}
	return strings.Join(out, ", ")
}
