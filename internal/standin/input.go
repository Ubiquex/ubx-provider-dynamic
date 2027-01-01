package standin

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Input is what a client has to say to make a thing.
type Input struct {
	// Path has the values of the parameters in the path of the create and in
	// the path that the thing is read at, as far as a client can know them.
	Path map[string]string
	Body map[string]any
	// Giver says who gives the ID, which is the value of the parameter Param.
	Giver Giver
	Param string
	// At is where the answer to the create has it, if the API gives it, and where
	// the body has it, if that names the thing.
	At []string
	// Again is that a second request can say that it is the first one again.
	Again bool
	// Made is false if the create doesn't make what is read there.
	Made bool
}

// Smallest is the smallest valid input for a create, given by its method and
// path, of a thing that is read at another path of the spec.
func (s *Standin) Smallest(method, create, read string) (Input, error) {
	return s.input(method, create, read, least)
}

// Fullest is the same with everything that a user can set. Of a oneOf it has the
// first branch.
func (s *Standin) Fullest(method, create, read string) (Input, error) {
	return s.input(method, create, read, most)
}

func (s *Standin) input(method, create, read string, e extent) (Input, error) {
	if s.spec.bare {
		return s.googleInput(read, e)
	}
	from, item := s.spec.route(create), s.spec.route(read)
	if from == nil || from.ops[method] == nil || item == nil || item.ops["GET"] == nil {
		return Input{}, fmt.Errorf("the spec has no %s %s that is read at %s", method, create, read)
	}
	o := from.ops[method]
	in := Input{Path: map[string]string{}, Giver: Unsaid}
	in.Body, _ = s.spec.make(s.spec.shape(s.spec.bodyOf(o)), e, 0).(map[string]any)
	if in.Body == nil {
		in.Body = map[string]any{}
	}
	names := item.names()
	in.Param = names[len(names)-1]
	for _, op := range []*operation{o, item.ops["GET"]} {
		for _, p := range op.params {
			if p.in != "path" || in.Path[p.name] != "" {
				continue
			}
			switch v := s.spec.smallest(p.schema); {
			case p.raw:
				in.Path[p.name] = "subscriptions/00000000-0000-0000-0000-000000000000/resourceGroups/example"
			case v == nil || v == "":
				in.Path[p.name] = "example"
			default:
				in.Path[p.name] = fmt.Sprint(v)
			}
		}
	}
	known := slices.Contains(from.names(), in.Param)

	i := slices.IndexFunc(s.spec.makes(o), func(h home) bool { return h.route == item })
	if in.Made = i >= 0; !in.Made {
		if !known {
			delete(in.Path, in.Param)
		} else {
			in.Giver = ByAddress
		}
		return in, nil
	}
	if h := s.spec.makes(o)[i]; h.fill != nil {
		for _, name := range []string{"name", "tag_name", "ref"} {
			if p := s.spec.allProps(s.spec.bodyOf(o))[name]; p != nil && in.Body[name] == nil {
				in.Body[name] = s.spec.smallest(p)
			}
		}
		if ref := text(in.Body["ref"]); ref != "" && !strings.HasPrefix(ref, "refs/") {
			in.Body["ref"] = "refs/heads/" + ref
		}
		maps.Copy(in.Path, s.mine(h.fill(in.Body)))
		for name, v := range in.Body {
			if v == in.Path[in.Param] {
				in.At = []string{name}
			}
		}
		in.Giver = ByBody
		return in, nil
	}
	who := s.spec.identify(item, o)
	switch in.Giver = who.giver; in.Giver {
	case ByBody:
		body := s.spec.bodyOf(o)
		if valueAt(in.Body, who.inBody) == nil {
			for i := 1; i < len(who.inBody); i++ { // what the name is in has to be whole too
				if at := who.inBody[:i]; valueAt(in.Body, at) == nil {
					sh, _ := s.spec.at(body, at)
					put(in.Body, at, s.spec.make(sh, e, 0))
				}
			}
			sh, _ := s.spec.at(body, who.inBody)
			put(in.Body, who.inBody, s.spec.make(sh, least, 0))
		}
		in.At = who.inBody
		in.Path[in.Param] = fmt.Sprint(valueAt(in.Body, who.inBody))
		for name, at := range s.spec.beside(item, o) {
			put(in.Body, at, in.Path[name])
		}
	case ByAPI, Unsaid:
		delete(in.Path, in.Param)
		in.At = s.spec.whereID(o.answer, s.spec.place(o.answer, s.spec.bodyOf(o)), item)
		if at := s.spec.forgotten(in.At, item, s.spec.bodyOf(o)); at != nil {
			in.At = at
		}
	}
	return in, nil
}

// Change is one property of a body with a new value.
type Change struct {
	Path  []string
	Value any
}

// wantsMore is that a change of an object needs something in it that nobody
// knows: it wasn't sent, and no answer has it, or not as a request takes it.
func (s *Standin) wantsMore(is *shape, props map[string]any, path []string, in Input) bool {
	for name := range is.required {
		sh, at := s.spec.shape(props[name]), append(slices.Clone(path), name)
		if props[name] == nil || sh.readOnly || valueAt(in.Body, at) != nil || len(sh.enum) == 1 || !s.spec.settable(props[name]) {
			continue
		}
		now := s.shown(at)
		if now == nil {
			return true
		}
		if _, wrong := s.check(sh, s.spec.toSend(sh, now), "", 0); slices.ContainsFunc(wrong, func(c complaint) bool { return c.reason == Value }) && sh.enum == nil {
			return true
		}
	}
	return false
}

// known is a value without what neither the create nor the change has a
// property for. An answer can say more about a tag than anybody can write.
func (s *Spec) known(v any, takes ...*shape) any {
	switch v := v.(type) {
	case []any:
		var items []*shape
		for _, sh := range takes {
			if sh.items == nil {
				return v
			}
			items = append(items, s.shape(sh.items))
		}
		for i := range v {
			v[i] = s.known(v[i], items...)
		}
	case map[string]any:
		for name := range v {
			var in []*shape
			for _, sh := range takes {
				props := s.propsOf(sh, 0)
				if sh.values != nil || len(props) == 0 {
					return v
				}
				if props[name] != nil {
					in = append(in, s.shape(props[name]))
				}
			}
			if v[name] = s.known(v[name], in...); len(in) == 0 {
				delete(v, name)
			}
		}
	}
	return v
}

// withSent is a new list with what was sent in its elements and no answer has.
// Somebody who changes one thing in an element still writes the rest.
func withSent(v, now any, sent []any) any {
	list, _ := v.([]any)
	was, _ := now.([]any)
	if len(list) != len(sent) || len(was) != len(sent) {
		return v
	}
	for i := range list {
		one, old := asMap(list[i]), asMap(was[i])
		for name, e := range asMap(sent[i]) {
			if one != nil && old[name] == nil && one[name] == nil {
				one[name] = e
			}
		}
	}
	return list
}

// settable is that a client can say something with a value: it isn't an object
// in which everything is only for reading.
func (s *Spec) settable(v any) bool {
	props := s.allProps(v)
	for _, p := range props {
		if !s.shape(p).readOnly {
			return true
		}
	}
	return len(props) == 0
}

// changing is what Changes has to know about the thing at a path.
type changing struct {
	bodies  []any // of the operations that change it
	marks   []any // the schemas that can say of a property that only a create sets it
	created any
	get     *operation
	who     identity
	beside  map[string][]string
	id      []string        // where an answer has the ID
	where   map[string]bool // what is in the address too
}

func (s *Standin) changing(read string) (*changing, Reason) {
	if s.spec.bare {
		return s.changingGoogle(read)
	}
	item := s.spec.route(read)
	var bodies, marks []any
	for _, method := range []string{"PATCH", "PUT"} {
		if o := item.ops[method]; o != nil {
			bodies = append(bodies, s.spec.bodyOf(o))
		}
	}
	if len(bodies) == 0 {
		return nil, Path
	}
	var created any
	for _, t := range s.things {
		created = t.create
		marks = append(marks, created)
	}
	marks = append(append(marks, bodies...), s.spec.thingIn(item.ops["GET"], s.place))
	who, beside := identity{}, map[string][]string{}
	for _, r := range s.spec.routes {
		for _, c := range r.ops {
			for _, h := range s.spec.makes(c) {
				if h.route == item && h.fill == nil && who.inBody == nil {
					who, beside = s.spec.identify(item, c), s.spec.beside(item, c)
				}
			}
		}
	}
	get := item.ops["GET"]
	id := s.spec.whereID(get.answer, s.place, get.route)
	if n := len(s.place); len(id) > n && slices.Equal(id[:n], s.place) {
		id = id[n:]
	}
	where := map[string]bool{} // what is in the address too
	for _, name := range item.names() {
		where[Letters(name)] = true
	}
	return &changing{bodies, marks, created, get, who, beside, id, where}, ""
}

// Changes are what can be changed on the thing that was read last, one at a
// time: the properties that the API takes in a change and shows in an answer,
// without the ones that say which thing it is. A PATCH and a PUT count both,
// and it is for the provider to use the one that takes the property. The
// reason is Path if the API has no way to change the thing, and Missing if
// there is nothing that it both takes and shows.
//
// They are in a fixed order, so that a run can be repeated: first the single
// values, then what is in the input already, then what is less deep, then by
// name.
func (s *Standin) Changes(read string, in Input) ([]Change, Reason) {
	from, reason := s.changing(read)
	if reason != "" {
		return nil, reason
	}
	bodies, marks, created, get, where := from.bodies, from.marks, from.created, from.get, from.where
	who, beside, id := from.who, from.beside, from.id
	type candidate struct {
		change Change
		sent   bool
		plain  bool // one value, not an object or an array
	}
	var all []candidate
	var walk func(schema any, path []string)
	walk = func(schema any, path []string) {
		is := s.spec.kindOfThing(s.spec.shape(schema), s.shown(path))
		props := s.spec.propsOf(is, 0)
		if s.wantsMore(is, props, path, in) {
			return
		}
		for _, name := range sortedKeys(props) {
			sh := s.spec.shape(props[name])
			at := append(slices.Clone(path), name)
			if name == is.by {
				continue // with another one it isn't the same thing
			}
			if s.nullIsUnset && len(at) == 1 && (name == "apiVersion" || name == "kind") {
				continue // Kubernetes: they say what the object is
			}
			if s.spec.bare && isTag(name) {
				continue // it says which state a thing has
			}
			if s.spec.fold && (name == "provisioningState" || strings.EqualFold(name, "etag")) {
				continue // the API sets them, whatever a spec says
			}
			if sh.readOnly || sh.writeOnly || slices.Equal(at, who.inBody) || slices.Equal(at, beside[name]) || slices.Equal(at, id) || len(at) == 1 && where[Letters(name)] || Letters(name) == Letters(in.Param) || s.spec.onlyCreated(at, marks) {
				continue
			}
			if len(s.spec.allProps(props[name])) > 0 && len(at) < 3 {
				walk(props[name], at)
				continue
			}
			now := s.shown(at)
			if now == nil {
				continue
			}
			v := another(s.spec, sh, now)
			if v != nil && !s.spec.marked { // without what only the API sets in it
				if v = s.spec.toSend(sh, v); fmt.Sprint(s.spec.toSend(sh, now)) == fmt.Sprint(v) {
					continue
				}
			}
			takes := []*shape{sh}
			if made := s.spec.under(created, at); made != nil { // a create doesn't take the members of a group
				takes = append(takes, s.spec.shape(made))
			}
			v = s.spec.known(v, takes...)
			if had, ok := valueAt(in.Body, at).([]any); ok {
				v = withSent(v, now, had)
			}
			if had, ok := valueAt(in.Body, at).(map[string]any); ok && s.hidesIn(had, at) {
				continue // the answer has only a part of it, and the rest would be gone
			}
			if v != nil && s.showable(get, at, v) && s.stillFits(created, in.Body, at, v) {
				all = append(all, candidate{Change{at, v}, valueAt(in.Body, at) != nil, sh.kind != "array" && sh.kind != "object"})
			}
		}
	}
	for _, body := range bodies {
		if body != nil {
			walk(body, nil)
		}
	}
	if len(all) == 0 {
		return nil, Missing
	}
	slices.SortStableFunc(all, func(a, b candidate) int {
		for _, is := range [][2]bool{{a.plain, b.plain}, {a.sent, b.sent}} {
			if is[0] != is[1] {
				if is[0] {
					return -1
				}
				return 1
			}
		}
		if d := len(a.change.Path) - len(b.change.Path); d != 0 {
			return d
		}
		return strings.Compare(strings.Join(a.change.Path, "."), strings.Join(b.change.Path, "."))
	})
	var out []Change
	for i, c := range all {
		if i == 0 || !slices.Equal(c.change.Path, all[i-1].change.Path) { // both operations can take it
			out = append(out, c.change)
		}
	}
	return out, ""
}

// stillFits says whether a thing that is one of several kinds is still one of
// them with another value: an app for end users at Cloudflare has to have OAuth
// enabled, and only one of another kind can have it off.
func (s *Standin) stillFits(schema any, body map[string]any, at []string, v any) bool {
	sh := s.spec.shape(schema)
	if len(sh.branches) == 0 || valueAt(body, at) == nil {
		return true
	}
	fits := func(body any) bool {
		want := fmt.Sprint(body)
		kept, wrong := s.check(sh, body, "", 0)
		return len(wrong) == 0 && fmt.Sprint(kept) == want
	}
	next := asMap(clone(body))
	put(next, at, v)
	return fits(next) || !fits(clone(body))
}

// toSend is a value without what only the API sets.
func (s *Spec) toSend(sh *shape, v any) any {
	switch v := v.(type) {
	case []any:
		out := make([]any, len(v))
		for i, e := range v {
			out[i] = s.toSend(s.shape(sh.items), e)
		}
		return out
	case map[string]any:
		out, props := map[string]any{}, s.propsOf(s.kindOfThing(sh, v), 0)
		for name, e := range v {
			if p := s.shape(props[name]); props[name] == nil {
				out[name] = e
			} else if !p.readOnly {
				out[name] = s.toSend(p, e)
			}
		}
		return out
	}
	return v
}

// thingIn is the schema of the thing in an answer.
func (s *Spec) thingIn(o *operation, place []string) any { return s.under(o.answer, place) }

// onlyCreated says whether one of the schemas of a thing says of a property that
// only a create can set it. Azure can say so in the answer alone.
func (s *Spec) onlyCreated(path []string, schemas []any) bool {
	for _, schema := range schemas {
		for _, name := range path {
			schema = s.allProps(schema)[name]
		}
		if sh := s.shape(schema); schema != nil && sh.fixed() {
			return true
		}
	}
	return false
}

// showable says whether the answer can have this value at all. Datadog has
// another type for the request than for the answer in a few places.
func (s *Standin) showable(get *operation, path []string, v any) bool {
	path = append(slices.Clone(s.place), path...)
	sh := s.spec.shape(get.answer)
	for i, name := range path {
		p, ok := s.spec.propsOf(s.spec.kindOfThing(sh, valueAt(asMap(s.seen), path[:i])), 0)[name]
		if !ok {
			return sh.values != nil || len(sh.props) == 0
		}
		sh = s.spec.shape(p)
	}
	plain := *sh
	plain.readOnly = false
	_, wrong := s.check(&plain, v, "", 0)
	return len(wrong) == 0
}

// shown is what the last answer to a GET has for a property of the body.
func (s *Standin) shown(path []string) any {
	in, _ := s.seen.(map[string]any)
	if len(s.place) > 0 && !s.Forgive[Wrapper] {
		in, _ = valueAt(in, s.place).(map[string]any)
	}
	if s.Forgive[Names] && s.Spell != nil {
		path = slices.Clone(path)
		for i := range path {
			path[i] = s.Spell(path[i])
		}
	}
	return valueAt(in, path)
}

// Adopting says which parameter the made-up ID is for, if ID is forgiven.
func (s *Standin) Adopting(param string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.adoptAs = param
}

// Hides says whether the API never shows a property of the body: it is marked
// so, or the answer has an object there that says what is in it, and this isn't.
func (s *Standin) Hides(path []string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hides(path)
}

func (s *Standin) hides(path []string) bool {
	for _, t := range s.things {
		schema, shown := t.create, any(nil)
		if t.home != nil && t.home.ops["GET"] != nil {
			shown = s.spec.thingIn(t.home.ops["GET"], s.place)
		}
		for i, name := range path {
			all := s.spec.allProps(schema)
			if schema = all[name]; schema == nil {
				return false
			}
			if sh := s.spec.shape(schema); sh.writeOnly && !sh.readOnly {
				return true
			}
			is := s.spec.allProps(shown)
			common := i > 0
			for other := range is {
				common = common || all[other] != nil
			}
			if len(is) > 0 && common && is[name] == nil {
				return true
			}
			shown = is[name]
		}
	}
	return false
}

// hidesIn says whether there is something in v that the API never shows.
func (s *Standin) hidesIn(v map[string]any, path []string) bool {
	for name, e := range v {
		at := append(slices.Clone(path), name)
		in, _ := e.(map[string]any)
		if s.hides(at) || s.hidesIn(in, at) {
			return true
		}
	}
	return false
}

// Shows says whether the last answer to a GET has this value for a property
// of the body.
func (s *Standin) Shows(c Change) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.shown(c.Path)
	a, _ := json.Marshal(now)
	b, _ := json.Marshal(c.Value)
	return now != nil && string(a) == string(b)
}

// At is what the last answer to a GET has for a property of the body.
func (s *Standin) At(path []string) any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.shown(path)
}

// Seen is the last answer to a GET, and the path of the wrapper in it that has
// the thing, if there is one.
func (s *Standin) Seen() (any, []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.seen, s.place
}

// another is a value that isn't now, or nil if there is only one.
func another(s *Spec, sh *shape, now any) any {
	for _, e := range sh.enum {
		if e != nil && fmt.Sprint(e) != fmt.Sprint(now) {
			return e
		}
	}
	if sh.enum != nil {
		return nil
	}
	switch now := now.(type) {
	case bool:
		return !now
	case json.Number:
		if i, err := now.Int64(); err == nil {
			return json.Number(fmt.Sprint(i + 1))
		}
	case string:
		switch sh.format {
		case "date-time":
			return "2026-02-03T04:05:06Z"
		case "date":
			return "2026-02-03"
		case "uuid":
			return "16fd2706-8baf-433b-82eb-8c7fada847da"
		case "ipv4":
			return "192.0.2.2"
		case "email":
			return "other@example.com"
		}
		if strings.HasSuffix(now, "2") {
			return now[:len(now)-1] + "3"
		}
		if sh.maxLength > 0 && len(now) >= sh.maxLength {
			return now[:len(now)-1] + "2"
		}
		return now + "2"
	case map[string]any:
		if v := s.shape(sh.values); sh.values != nil && v.kind == "string" && v.enum == nil {
			return map[string]any{"changed": "yes"}
		}
		if sh.values != nil && s.marked {
			for _, name := range sortedKeys(now) {
				if v := another(s, s.shape(sh.values), now[name]); v != nil {
					out := maps.Clone(now)
					out[name] = v
					return out
				}
			}
			if v := s.smallest(sh.values); len(now) == 0 && v != nil {
				return map[string]any{"example": v}
			}
		}
		props := s.propsOf(s.kindOfThing(sh, now), 0)
		if len(props) == 0 && sh.values == nil && !sh.closed { // a policy, or a map of anything
			return map[string]any{"changed": "yes"}
		}
		for _, name := range sortedKeys(props) {
			p := s.shape(props[name])
			if now[name] == nil || name == sh.by || p.readOnly || p.writeOnly || p.fixed() || isID(name) && !s.marked {
				continue
			}
			if v := another(s, p, now[name]); v != nil {
				out := maps.Clone(now)
				out[name] = v
				return out
			}
		}
		for _, name := range sortedKeys(props) { // nothing to change, so something to add
			if p := s.shape(props[name]); s.marked && now[name] == nil && !p.readOnly && !p.writeOnly && !p.fixed() {
				if v := s.smallest(props[name]); v != nil && !s.fixed(p, v) {
					out := maps.Clone(now)
					out[name] = v
					return out
				}
			}
		}
	case []any:
		if len(now) == 0 || sh.items == nil {
			return nil
		}
		if v := another(s, s.shape(sh.items), now[0]); v != nil {
			return append([]any{v}, now[1:]...)
		}
	}
	return nil
}

// fixed says whether v has something in it that only a create can have.
func (s *Spec) fixed(sh *shape, v any) bool {
	switch v := v.(type) {
	case map[string]any:
		props := s.propsOf(sh, 0)
		for name, e := range v {
			if p := s.shape(props[name]); p.fixed() || s.fixed(p, e) {
				return true
			}
		}
	case []any:
		for _, e := range v {
			if s.fixed(s.shape(sh.items), e) {
				return true
			}
		}
	}
	return false
}

func valueAt(m map[string]any, path []string) any {
	var at any = m
	for _, name := range path {
		in, _ := at.(map[string]any)
		if at = in[name]; at == nil {
			return nil
		}
	}
	return at
}
