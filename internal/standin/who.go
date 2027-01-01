package standin

import (
	"slices"
	"strings"
)

// Giver says who gives a new thing its ID.
type Giver string

const (
	// ByAddress: the client writes the ID into the path of the create.
	ByAddress Giver = "address"
	// ByBody: the client names the thing in the body.
	ByBody Giver = "body"
	// ByAPI: the API makes the ID, and its answer has it.
	ByAPI Giver = "api"
	// Unsaid: the API makes the ID, and the spec doesn't say where the
	// client finds it.
	Unsaid Giver = "unsaid"
)

// The rule for who gives the ID. A spec has no word for it, so this is what is
// used, for a create and the path {x} that its thing is read at:
//
//  1. A PUT, or a POST, to the path of the thing itself: the client gives it.
//     Azure has this for nearly everything.
//  2. Otherwise the answer is searched for the property that {x} means. For
//     hook_id that is hook_id, then id, for issue_number it is number, for
//     team_slug slug and for bucket_name name. id, uuid, uid, guid and
//     identifier stand for each other. It may be inside metadata, data or
//     data.attributes. If there is nothing, it is id, and then name. If {x} is
//     a number, a property that is a string isn't it.
//  3. If the body has the same property and it isn't only for reading, the
//     client gives it. The exception is a property that is an ID by its name
//     and isn't required: then the API gives one. The client also gives it if
//     the body requires a property with the name of {x} itself.
//  4. Otherwise the API gives it.
//
// TestWhoGivesTheID compares it with the real answers in the specs of GitHub
// and DigitalOcean, and with the documentation of the others.
type identity struct {
	giver Giver
	// inBody is where the client writes it, for ByBody.
	inBody []string
}

func (s *Spec) identify(item *route, create *operation) identity {
	names := item.names()
	x := names[len(names)-1]
	if create.route == item {
		return identity{giver: ByAddress}
	}
	body := s.bodyOf(create)
	var found []string
	for _, answer := range []any{create.answer, item.ops["GET"].answer} {
		if found = s.whereID(answer, s.place(answer, body), item); found != nil {
			break
		}
	}
	if in := s.forgotten(found, item, body); in != nil {
		found = in
	}
	var sent []string
	if found != nil {
		sent = s.same(body, found)
	} else {
		sent = s.search(body, nil, meanings(x))
	}
	if own := s.search(body, nil, meanings(x)[:1]); own != nil {
		if sh, required := s.at(body, own); required && !sh.readOnly {
			sent = own
		}
	}
	if sent != nil {
		if sh, required := s.at(body, sent); !sh.readOnly && (required || !isID(sent[len(sent)-1])) {
			return identity{giver: ByBody, inBody: sent}
		}
	}
	if found == nil {
		return identity{giver: Unsaid}
	}
	return identity{giver: ByAPI}
}

// forgotten is where a read has the ID, if the schema of the answer to a create
// has only a name for it. The answer has it all the same, as DigitalOcean's
// example of a new NAT gateway shows.
func (s *Spec) forgotten(found []string, item *route, body any) []string {
	w := words(item.names()[len(item.names())-1])
	if len(found) == 0 || found[len(found)-1] != "name" || !slices.Contains(idWords, w[len(w)-1]) {
		return nil
	}
	answer := item.ops["GET"].answer
	if in := s.whereID(answer, s.place(answer, body), item); in != nil && in[len(in)-1] != "name" {
		return in
	}
	return nil
}

var idWords = []string{"id", "uuid", "uid", "guid", "identifier"}

func isID(name string) bool {
	w := words(name)
	return slices.Contains(append([]string{"number", "sha", "token"}, idWords...), w[len(w)-1])
}

// meanings are the names that a property for {x} can have, the best first.
func meanings(x string) []string {
	w := words(x)
	var out []string
	for i := range w {
		out = append(out, strings.Join(w[i:], ""))
	}
	if n := len(out); n > 2 && slices.Contains(idWords, w[n-1]) {
		// What is shared has a resource_id, and the share of it, which is at
		// {share_resource_id}, an id: both are in the answer (Cloudflare's spec).
		out = append([]string{out[0], out[n-1]}, out[1:n-1]...)
	}
	if last := w[len(w)-1]; slices.Contains(idWords, last) {
		out = append(append(out, idWords...), "tag") // "tag: Sending subdomain identifier", at Cloudflare
		if len(w) > 1 {
			out = append(out, strings.Join(w[:len(w)-1], ""))
		}
	} else if last != "name" && strings.HasSuffix(last, "name") {
		out = append(out, "name", "login")
	} else if last == "ipv6" {
		out = append(out, "ip") // DigitalOcean's {reserved_ipv6} is reserved_ipv6.ip
	}
	for i := range w {
		out = append(out, strings.Join(w[i:], "")+"name") // {dispatch_namespace} is namespace_name
	}
	return out
}

// whereID is the path of the property that has the value of the last parameter
// of item in an answer, starting at place. It is nil if there is none.
func (s *Spec) whereID(answer any, place []string, item *route) []string {
	if answer == nil {
		return nil
	}
	names := item.names()
	x := names[len(names)-1]
	number := false
	for _, p := range item.ops["GET"].params {
		number = number || p.name == x && s.shape(p.schema).kind == "integer"
	}
	for _, names := range [][]string{meanings(x), idWords, {"name"}} {
		if found := s.search(answer, place, names); found != nil {
			// GitHub's {gpg_key_id} is a number, so it is id and not key_id,
			// which is a string.
			if sh, _ := s.at(answer, found); !number || sh.kind != "string" {
				return found
			}
		}
	}
	top := s.allProps(answer)
	for _, name := range sortedKeys(top) {
		if len(s.allProps(top[name])) > 0 {
			if found := s.search(answer, []string{name}, meanings(x)); found != nil {
				return found
			}
		}
	}
	// Or it is one deeper: a new DLP dataset of Cloudflare is result.dataset,
	// beside its version.
	inside := s.allProps(s.under(answer, place))
	for _, name := range sortedKeys(inside) {
		if len(place) > 0 && Letters(name) == strings.Join(words(x)[:len(words(x))-1], "") && len(s.allProps(inside[name])) > 0 {
			if found := s.search(answer, append(slices.Clone(place), name), meanings(x)); found != nil {
				return found
			}
		}
	}
	for _, kind := range s.shape(s.under(answer, place)).branches { // each kind of a thing can have one
		if found := s.search(kind, nil, append(meanings(x), idWords...)); found != nil && isID(found[len(found)-1]) {
			return append(slices.Clone(place), found...)
		}
	}
	// Some creates take one and answer with a list of it, as Datadog's
	// POST /api/v1/slo, and one answers with nothing but the ID, as Cloudflare's
	// POST …/crawl.
	var alone []string
	for _, name := range sortedKeys(top) {
		sh := s.shape(top[name])
		if sh.kind == "string" {
			alone = append(alone, name)
		}
		if sh.kind == "array" && sh.items != nil && (len(place) == 0 || name == place[0]) {
			for _, names := range [][]string{meanings(x), idWords} {
				if found := s.search(sh.items, nil, names); found != nil && isID(found[len(found)-1]) {
					return append([]string{name}, found...)
				}
			}
		}
	}
	if w := words(x); len(alone) == 1 && Letters(alone[0]) == "result" && slices.Contains(idWords, w[len(w)-1]) {
		return alone
	}
	return nil
}

// under is the schema of what is at a path.
func (s *Spec) under(schema any, path []string) any {
	for _, name := range path {
		schema = s.allProps(schema)[name]
	}
	return schema
}

func (s *Spec) search(schema any, place, names []string) []string {
	if schema == nil {
		return nil
	}
	schema = s.under(schema, place)
	props := s.allProps(schema)
	in := func(props map[string]any, path []string) []string {
		for _, want := range names {
			for _, name := range sortedKeys(props) {
				if Letters(name) == want {
					if k := s.shape(props[name]).kind; k == "string" || k == "integer" || k == "number" {
						return append(slices.Clone(path), name)
					}
				}
			}
		}
		return nil
	}
	if found := in(props, place); found != nil {
		return found
	}
	for _, inner := range [][]string{{"metadata"}, {"data"}, {"data", "attributes"}} {
		var p any = schema
		for _, name := range inner {
			p = s.allProps(p)[name]
		}
		if p != nil {
			if found := in(s.allProps(p), append(slices.Clone(place), inner...)); found != nil {
				return found
			}
		}
	}
	return nil
}

// same is the property of a body that is the one at found in an answer. The
// answer may have it one level down, in a wrapper.
func (s *Spec) same(body any, found []string) []string {
	for _, path := range [][]string{found, found[1:], found[min(2, len(found)):]} {
		if len(path) == 0 || body == nil {
			continue
		}
		var out []string
		props := s.allProps(body)
		for _, want := range path {
			i := slices.IndexFunc(sortedKeys(props), func(name string) bool { return Letters(name) == Letters(want) })
			if i < 0 {
				break
			}
			name := sortedKeys(props)[i]
			out, props = append(out, name), s.allProps(props[name])
		}
		if len(out) == len(path) {
			return out
		}
	}
	return nil
}

// at is the property at path, and whether a body without it is refused.
func (s *Spec) at(schema any, path []string) (sh *shape, required bool) {
	sh, required = s.shape(schema), true
	for _, name := range path {
		if sh.items != nil {
			sh, schema = s.shape(sh.items), sh.items
		}
		required = required && sh.required[name]
		sh = s.shape(s.allProps(schema)[name])
		schema = s.allProps(schema)[name]
	}
	return sh, required
}

// place is the path of the property of an answer that has the thing, or nil if
// the answer is the thing itself. It is the object that has the most of what the body
// has. If the two have nothing in common, it is the one with an ID. An answer
// that has an ID at the top is the thing. If the object has nothing but another
// one that has something in common with the body, it is that one: Cloudflare
// answers with result.gre_tunnel. At last it is what stands alone beside success.
func (s *Spec) place(answer, body any) []string {
	if answer == nil || s.bare {
		return nil
	}
	top := s.allProps(answer)
	want := map[string]bool{}
	if body != nil {
		for name := range s.allProps(body) {
			want[Letters(name)] = true
		}
	}
	shared := func(props map[string]any) (n int) {
		for name := range props {
			if want[Letters(name)] {
				n++
			}
		}
		return n
	}
	best, place := shared(top), []string(nil)
	if len(s.search(answer, nil, idWords)) == 1 {
		return nil
	}
	hasID := len(s.search(answer, nil, []string{"name"})) == 1
	for _, name := range sortedKeys(top) {
		sh := s.shape(top[name])
		if sh.kind != "object" && len(sh.branches) == 0 {
			continue
		}
		props := s.allProps(top[name])
		if n := shared(props); n > best || n == 0 && best == 0 && place == nil && !hasID && s.search(onlyProps(props), nil, append([]string{"name"}, idWords...)) != nil {
			best, place = n, []string{name}
		}
		if only := sortedKeys(props); len(only) == 1 && !want[Letters(only[0])] {
			if n := shared(s.allProps(props[only[0]])); n > best {
				best, place = n, []string{name, only[0]}
			}
		}
	}
	if place == nil && best == 0 && top["success"] != nil {
		// Whatever is beside success is the thing, if there is one.
		var alone []string
		for _, name := range sortedKeys(top) {
			if sh := s.shape(top[name]); sh.kind == "object" && len(s.allProps(top[name])) > 0 && !strings.HasSuffix(name, "_info") {
				alone = append(alone, name)
			}
		}
		if len(alone) == 1 {
			return alone
		}
	}
	return place
}

// onlyProps is a schema of nothing but these properties.
func onlyProps(props map[string]any) any {
	return map[string]any{"type": "object", "properties": props}
}

func (s *Spec) bodyOf(o *operation) any {
	body := s.wholeBody(o)
	if s.several(o) {
		return s.shape(body).items
	}
	return body
}

// several is that an operation makes as many things as there are in the list
// that it takes. It then answers with a list of them.
func (s *Spec) several(o *operation) bool {
	if o == nil || o.method != "POST" {
		return false
	}
	list := s.shape(s.wholeBody(o))
	return list.kind == "array" && list.items != nil && len(s.allProps(list.items)) > 0
}

func (s *Spec) wholeBody(o *operation) any {
	if o == nil {
		return nil
	}
	for _, media := range sortedKeys(o.bodies) {
		if takesJSON(media) {
			return o.bodies[media]
		}
	}
	for _, media := range sortedKeys(o.bodies) {
		return o.bodies[media]
	}
	return nil
}

// home is a path that a new thing is read at. fill gives the values of the
// parameters that the path of the create doesn't have, if the body has them.
// Without it the rule for the ID holds.
type home struct {
	route *route
	fill  func(body map[string]any) map[string]string
}

// octocat is whose login it is, if Standin.Login doesn't say it.
const octocat = "octocat"

// elsewhere are creates whose thing is read at a path that isn't under the
// path of the create, as the documentation of the API has it.
var elsewhere = map[string][]struct {
	template string
	fill     func(body map[string]any) map[string]string
}{
	// "POST /user/repos: Creates a new repository for the authenticated
	// user", and "GET /repos/{owner}/{repo}":
	// https://docs.github.com/rest/repos/repos#create-a-repository-for-the-authenticated-user
	"/user/repos": {{"/repos/{owner}/{repo}", func(body map[string]any) map[string]string {
		return map[string]string{"owner": octocat, "repo": text(body["name"])}
	}}},
	// A release has two addresses, the second by its tag:
	// https://docs.github.com/rest/releases/releases#get-a-release-by-tag-name
	"/repos/{owner}/{repo}/releases": {{"/repos/{owner}/{repo}/releases/tags/{tag}", func(body map[string]any) map[string]string {
		return map[string]string{"tag": text(body["tag_name"])}
	}}},
	// "The ref in the URL must be formatted as heads/<branch name> for
	// branches", and the one in the body starts with refs/:
	// https://docs.github.com/rest/git/refs#get-a-reference
	"/repos/{owner}/{repo}/git/refs": {{"/repos/{owner}/{repo}/git/ref/{ref}", func(body map[string]any) map[string]string {
		return map[string]string{"ref": strings.TrimPrefix(text(body["ref"]), "refs/")}
	}}},
	// The older address has the number of the team, the newer one its
	// organization and slug:
	// https://docs.github.com/rest/teams/members#get-team-membership-for-a-user-legacy
	"/teams/{team_id}/memberships/{username}": {{"/orgs/{org}/teams/{team_slug}/memberships/{username}", func(map[string]any) map[string]string {
		return map[string]string{"org": "example", "team_slug": "example"}
	}}},
	// "Create a RUM operation" takes a name, and "Get a RUM operation by
	// name" has it in the path (Datadog's spec, v2).
	"/api/v2/rum/operations": {{"/api/v2/rum/operations/by-name/{name}", func(body map[string]any) map[string]string {
		return map[string]string{"name": text(valueAt(body, []string{"data", "attributes", "name"}))}
	}}},
	// "Upload videos from a URL" makes a video like any other:
	// https://developers.cloudflare.com/api/resources/stream/subresources/copy/methods/create/
	"/accounts/{account_id}/stream/copy": {{"/accounts/{account_id}/stream/{identifier}", nil}},
	// The same under the name that it has since 2026, with the same words.
	"/accounts/{account_id}/media/copy": {{"/accounts/{account_id}/media/{identifier}", nil}},
	// "Create a web or API operation" is for one, and the path without item
	// for many (Cloudflare's spec).
	"/zones/{zone_id}/api_gateway/operations/item": {{"/zones/{zone_id}/api_gateway/operations/{operation_id}", nil}},
	// "Create a content export" answers with an export job, and "Get a single
	// export job" has its ID (Cloudflare's spec).
	"/accounts/{account_id}/data-security/posture/content/export": {{"/accounts/{account_id}/data-security/posture/exports/{id}", nil}},
}

// makes are the paths that the new thing of a create is read at, the first
// one with its ID. There are none if the operation makes nothing that can be
// read, like one that renames or restores something.
func (s *Spec) makes(o *operation) []home {
	if o == nil || o.method != "POST" && o.method != "PUT" {
		return nil
	}
	r := o.route
	var out []home
	if _, isItem := whole(r.parts[len(r.parts)-1]); isItem && r.ops["GET"] != nil {
		out = []home{{route: r}}
	}
	for _, item := range s.routes {
		if item.ops["GET"] == nil || len(item.parts) < 2 {
			continue
		}
		if _, ok := whole(item.parts[len(item.parts)-1]); !ok {
			continue
		}
		above := item.parts[:len(item.parts)-1]
		if made := slices.Concat(above, []string{"create"}); o.method == "POST" && len(made) == len(r.parts) && r.parts[len(above)] == "create" && s.matches(r, r.parts, made, map[string]string{}) {
			out = append(out, home{route: item}) // Cloudflare's events/queries/create
			continue
		}
		// A PUT to a collection replaces all of it, except where it answers
		// with one thing.
		sameThing := o.answer != nil && ref(o.answer) != "" && ref(o.answer) == ref(item.ops["GET"].answer)
		if len(above) == len(r.parts) && s.matches(r, r.parts, above, map[string]string{}) && (o.method == "POST" || sameThing) {
			// A few lists have a parameter at the end, as in
			// POST /api/v2/widgets/{experience_type}, and what they make is
			// below them. Otherwise it is made at the path itself.
			if len(out) == 0 || out[0].route != r || o.method == "POST" && sameThing && ref(o.answer) != ref(r.ops["GET"].answer) {
				out = append([]home{{route: item}}, slices.DeleteFunc(out, func(h home) bool { return h.route == r })...)
			}
		} else if sameThing && s.flat(r, item) {
			out = append(out, home{route: item})
		}
	}
	for _, e := range elsewhere[r.template] {
		if item := s.route(e.template); item != nil {
			out = slices.DeleteFunc(out, func(h home) bool { return h.route == item })
			out = append(out, home{route: item, fill: e.fill})
		}
	}
	return out
}

// flat says that a thing is made under its parent and read without it, as in
// POST /repos/{owner}/{repo}/pulls/{pull_number}/comments and
// GET /repos/{owner}/{repo}/pulls/comments/{comment_id}: the last fixed word
// is the same, and the create knows all but the ID.
func (s *Spec) flat(create, item *route) bool {
	last := create.parts[len(create.parts)-1]
	if strings.Contains(last, "{") || last != item.parts[len(item.parts)-2] {
		return false
	}
	known := create.names()
	names := item.names()
	for _, name := range names[:len(names)-1] {
		if !slices.Contains(known, name) {
			return false
		}
	}
	return true
}

func ref(schema any) string {
	m, _ := schema.(map[string]any)
	return text(m["$ref"])
}
