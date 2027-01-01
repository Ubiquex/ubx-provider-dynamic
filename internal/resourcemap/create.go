package resourcemap

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"

	"github.com/ubiquex/ubx-provider-dynamic/internal/discoverydoc"
	uschema "github.com/ubiquex/ubx-provider-dynamic/internal/schema"
)

// The rule for which operation creates what is read at a path. A spec has no
// word for it. The first of these that there is counts, and an operation makes
// "the thing" if its answer is what the read answers with:
//
//  1. a POST to the collection that the path is in, making the thing, or making
//     something with the same properties under another name
//  2. a POST to one word below the collection, making the thing. Cloudflare has
//     events/queries/create, and a POST to operations makes many at once where
//     one to operations/item makes one. It isn't this one if what it makes is
//     read below it: workflows/concurrency has things of its own.
//  3. a POST to the collection, whatever it answers
//  4. a POST to the path of the thing itself, making it. Datadog has a POST and
//     a PUT for the tags of a host, and the PUT is for changing them.
//  5. a PUT to the path of the thing itself, making it
//  6. either of the two with another answer, if its name says that it creates.
//     GitHub answers with nothing where a secret is made.
//  7. a PUT to the collection, making the thing
//  8. a POST to a collection of the same name somewhere else, making the thing,
//     if its schema has a name: a comment is made at issues/{number}/comments
//     and read at issues/comments/{id}. The one that knows the most of the path
//     of the read counts, then the one that asks for the least.
//
// Nothing else creates it. An operation that restores, copies or renames
// something answers with the thing too, and so does the create of the same kind
// of thing at another address.
//
// If there are two of the same place, the one with the first path and name
// counts, so the choice is the same at every start.

// operations are the operations of a document, by what their path is like.
type operations struct {
	posts, puts map[string][]op // by place
	named       map[string][]op // the POSTs by the last word of their path
	below       map[string][]op // the POSTs by the place of what they are one word below
	items       map[string]bool // the places that something with an ID is read below
}

// place is a path without the names of its parameters, which differ between the
// operations of one thing. Azure also writes a word in two ways, as in ApiKeys
// and APIKeys.
func place(path string) string {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	for i, p := range parts {
		if isParam(p) {
			parts[i] = "{}"
		} else {
			parts[i] = strings.ToLower(p)
		}
	}
	return strings.Join(parts, "/")
}

func isParam(part string) bool {
	return strings.HasPrefix(part, "{") && strings.HasSuffix(part, "}")
}

// split is a place without its last part, and that part.
func split(at string) (above, last string) {
	i := strings.LastIndex(at, "/")
	return at[:max(i, 0)], at[i+1:]
}

func index(ops []op) operations {
	x := operations{map[string][]op{}, map[string][]op{}, map[string][]op{}, map[string][]op{}, map[string]bool{}}
	for _, o := range ops {
		at := place(o.path)
		switch above, last := split(at); {
		case o.method == "GET" && last == "{}":
			x.items[above] = true
		case o.method == "PUT":
			x.puts[at] = append(x.puts[at], o)
		case o.method == "POST":
			x.posts[at] = append(x.posts[at], o)
			if last != "{}" {
				x.named[last] = append(x.named[last], o)
				x.below[above] = append(x.below[above], o)
			}
		}
	}
	return x
}

// creates finds the operation that makes what read answers with, or the name of one
// that says it does and doesn't.
func (x operations) creates(read op, noun string) (create *op, refused string) {
	ref, shown := ResponseSchema(read.sub)
	first := func(in []op, ok func(op) bool) bool {
		for _, o := range in {
			if create == nil && ok(o) {
				create = &o
			}
		}
		return create != nil
	}
	thing := func(o op) bool {
		other, answer := ResponseSchema(o.sub)
		if ref != "" || other != "" {
			return ref == other
		}
		return sameTopLevelProperties(shown, answer)
	}
	alike := func(o op) bool {
		_, answer := ResponseSchema(o.sub)
		if !sameTopLevelProperties(shown, answer) {
			return false
		}
		for name, p := range shown.Properties { // a list of them isn't the one
			if uschema.Said(p.Value).Type.Is("array") != uschema.Said(answer.Properties[name].Value).Type.Is("array") {
				return false
			}
		}
		return true
	}
	any := func(op) bool { return true }
	says := func(o op) bool {
		if !saysItMakes(o.sub.OperationID) {
			return false
		}
		if isKept(noun) && !strings.Contains(strings.ToLower(ref), "operation") {
			return true
		}
		refused = cmp.Or(refused, o.sub.OperationID)
		return false
	}
	self := place(read.path)
	collection, _ := split(self)
	if collection == "" {
		collection = "/" // there is none, and no place is like that
	}
	var word string // the last one of the collection that isn't a parameter
	for _, p := range strings.Split(collection, "/") {
		if p != "{}" {
			word = p
		}
	}

	switch {
	case first(x.posts[collection], thing):
	case first(x.posts[collection], alike):
	case first(x.below[collection], func(o op) bool { return !x.items[place(o.path)] && thing(o) }):
	case first(x.posts[collection], any):
	case first(x.posts[self], thing):
	case first(x.puts[self], thing):
	case first(slices.Concat(x.posts[self], x.puts[self]), says):
	case first(x.puts[collection], thing):
	default:
		elsewhere := slices.DeleteFunc(slices.Clone(x.named[word]), func(o op) bool { return ref == "" || !thing(o) })
		first(slices.SortedStableFunc(slices.Values(elsewhere), func(a, b op) int {
			return cmp.Or(cmp.Compare(unknown(read.path, a.path), unknown(read.path, b.path)),
				cmp.Compare(len(pathParams(a.path)), len(pathParams(b.path))),
				cmp.Compare(len(a.path), len(b.path)))
		}), any)
	}
	if create != nil {
		refused = ""
	}
	return create, refused
}

// said is the create of a document of Google, which has it where it belongs: a
// POST to the collection, or a PUT to the thing itself.
func (x operations) said(path string) *op {
	is := func(o op) bool { return discoverydoc.OwnOf(o.sub).Change == nil }
	for _, o := range x.puts[place(path)] {
		if o.path == path && is(o) {
			return &o
		}
	}
	for above, last := path, "}"; strings.HasSuffix(last, "}"); { // a record is above its name and its type
		at := strings.LastIndex(above, "/")
		if at < 0 {
			break
		}
		above, last = above[:at], above[:at]
		for _, o := range x.posts[place(above)] {
			if o.path == above && is(o) {
				return &o
			}
		}
	}
	return nil
}

// unknown is how many parameters above the thing itself the path of a read has
// and the path of a create doesn't.
func unknown(read, create string) (n int) {
	in, known := pathParams(read), pathParams(create)
	for _, p := range in[:max(len(in)-1, 0)] {
		if !slices.Contains(known, p) {
			n++
		}
	}
	return n
}

// writtenOut leaves out every path that the document has a second time with one of
// its parameters written out, and says so. Cloudflare has
// /{account_or_zone}/{account_or_zone_id}/access/apps/{app_id} beside
// /accounts/{account_id}/access/apps/{app_id} and /zones/{zone_id}/access/apps/{app_id},
// and the spec says that account_or_zone is accounts or zones. That is the same
// thing at the same place, and not one more type. If a value isn't written out, the
// path stays, because nothing else has that one.
func writtenOut(doc *openapi3.T, ops []op) (left []op, notes []Note) {
	has := map[string]bool{}
	for _, o := range ops {
		has[place(o.path)] = true
	}
	known := map[string]string{}
	for _, o := range ops {
		as, asked := known[o.path]
		if !asked {
			as = double(doc.Paths.Find(o.path), o.path, has)
			known[o.path] = as
			if as != "" && endsInPathParam(o.path) {
				notes = append(notes, Note{Path: o.path, Detail: "the spec has the same as " + as, NoType: true})
			}
		}
		if as == "" {
			left = append(left, o)
		}
	}
	return left, notes
}

// double are the paths that say the same as this one together, or "".
func double(item *openapi3.PathItem, path string, has map[string]bool) string {
	params := slices.Clone(item.Parameters)
	for _, o := range item.Operations() {
		params = append(params, o.Parameters...)
	}
	for _, p := range params {
		if p.Value == nil || p.Value.In != "path" || p.Value.Schema == nil || p.Value.Schema.Value == nil {
			continue
		}
		var all []string
		for _, is := range p.Value.Schema.Value.Enum {
			as := strings.Replace(path, "{"+p.Value.Name+"}", fmt.Sprint(is), 1)
			if as == path || !has[place(as)] {
				all = nil
				break
			}
			all = append(all, as)
		}
		if len(all) > 0 {
			return strings.Join(all, " and ")
		}
	}
	return ""
}

// operationsOf are the operations of a document in a fixed order.
func operationsOf(doc *openapi3.T) []op {
	var ops []op
	for _, path := range doc.Paths.InMatchingOrder() {
		item := doc.Paths.Find(path)
		if item == nil {
			continue
		}
		for _, o := range []op{{"GET", path, item.Get}, {"POST", path, item.Post}, {"PATCH", path, item.Patch}, {"PUT", path, item.Put}, {"DELETE", path, item.Delete}} {
			if o.sub != nil {
				ops = append(ops, o)
			}
		}
	}
	slices.SortStableFunc(ops, func(a, b op) int { return strings.Compare(a.path, b.path) })
	return ops
}
