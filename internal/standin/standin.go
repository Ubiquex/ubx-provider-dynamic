package standin

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
)

// Reason is why a request was refused, or why an answer doesn't help. The
// first ones are the stand-in's own. The rest are found by whoever uses it.
type Reason string

const (
	Path     Reason = "path"      // the spec has no such path or method
	Query    Reason = "query"     // a query parameter is required
	Header   Reason = "header"    // a header is required
	Media    Reason = "media"     // the body has a type that isn't taken
	NoBody   Reason = "no_body"   // a body is required
	Names    Reason = "names"     // a property is written in another way
	Null     Reason = "null"      // a property is null and can't be
	Unknown  Reason = "unknown"   // a property that the API doesn't have
	Missing  Reason = "missing"   // a property is required
	Value    Reason = "value"     // a value of the wrong kind
	ReadOnly Reason = "read_only" // a property that only the API sets
	Fixed    Reason = "fixed"     // a change of a property that only a create can set
	Waiting  Reason = "waiting"   // the work of the last request isn't done
	Other    Reason = "other"     // the create made something else, or nothing
	Unsent   Reason = "unsent"    // the user wrote a value, and the request lacks it
	Gone     Reason = "gone"      // there is no such thing
	ID       Reason = "id"        // there is one, under another ID

	NoAnswer Reason = "no_answer" // the answer to a write has no body

	// Wrapper is never a reason to refuse, and neither is NoAnswer. They are
	// here because a stand-in can forgive them.
	Wrapper Reason = "wrapper"
)

// Exchange is one request and what became of it.
type Exchange struct {
	Method, Path, Type, Body string
	Status                   int
	Answer                   string
	Reason                   Reason // empty if it was taken
	Text                     string
}

func (e Exchange) String() string {
	out := e.Method + " " + e.Path
	if e.Body != "" {
		out += " with " + e.Type + " " + e.Body
	}
	return fmt.Sprintf("%s: %d %s", out, e.Status, e.Text)
}

// Standin is an http.Handler that behaves like the API of a spec.
//
// It takes the things above the one in question as given: a hook can be made
// in any repository. And it asks for no login.
type Standin struct {
	spec *Spec
	mu   sync.Mutex

	things map[string]*thing // by address
	works  []*work           // by the number in the address for asking
	log    []Exchange
	made   []string // what the creates made, in words
	homes  map[*route]bool
	seen   any      // the last answer to a GET
	place  []string // where in it the thing is

	// google has the things of an API of Google by address, ops its operations,
	// and asked its requests by their requestId.
	google map[string]*oneOfGoogle
	ops    []*working
	asked  map[string]*before

	// policies has who may do what, by the address of the thing. Meddles is how many
	// writes somebody else comes before. Made is that only a thing that was made here has
	// a policy. Without it every address has one.
	policies map[string]*policy
	meddles  int
	Made     bool

	nullIsUnset bool
	merging     bool // the request on its way is a merge patch

	losing bool
	makes  int
	clock  int // goes on with every answer about a thing in Kubernetes
	deny   Deny

	// Forgive has the reasons that the stand-in doesn't insist on. It is for
	// finding out what a fix would bring: with Query forgiven, a type goes on
	// as if the provider had sent every query parameter.
	Forgive map[Reason]bool
	// Mask is what an answer has in the place of a value that is never shown.
	// Without it the answer doesn't have the property.
	Mask any
	// Login is the account at GitHub that the login is one of.
	Login string
	// Adopt is the ID that a new thing gets if ID is forgiven, and adoptAs the
	// property that a client may write it in.
	Adopt   string
	adoptAs string
	// Spell is how a name is written in an answer if Names is forgiven.
	Spell func(string) string
}

// mine puts the account of the login into an address that begins with it.
func (s *Standin) mine(at map[string]string) map[string]string {
	if at["owner"] == octocat && s.Login != "" {
		at["owner"] = s.Login
	}
	return at
}

// thing is what a create made.
type thing struct {
	body map[string]any // as it was sent, without what the API drops
	id   string
	name string // the parameter that the ID is for
	home *route // where it is read
	// fill makes the address from the body, if the create doesn't have it. With
	// another name in the body the thing is somewhere else then.
	fill func(body map[string]any) map[string]string
	// create is the body that the thing came from, for finding it in answers.
	create any
	// out is what was taken out, in the form of a body with nil in it.
	out map[string]any
	// work is what goes on with it, and gone is that it was deleted.
	work *work
	gone bool
	// writes is how often it was written, which its ETag comes from.
	writes int
	// version is the resourceVersion of a thing in Kubernetes.
	version *int
}

func (t *thing) etag() string { return fmt.Sprintf(`"%d"`, t.writes) }

// work is what an operation still does after its answer.
type work struct {
	asks   progress
	method string // of the operation
	of     *thing
	before map[string]any // what a change changes, until it is done
	at     string         // the address for asking
	asked  bool           // there, and it wasn't done yet
}

func (w *work) done() {
	if w.of.work == w {
		w.of.work, w.of.gone = nil, w.method == "DELETE"
	}
}

// New is the stand-in for a spec.
func New(spec *Spec) *Standin {
	s := &Standin{spec: spec}
	for _, r := range spec.routes {
		for _, o := range r.ops {
			s.nullIsUnset = s.nullIsUnset || o.raw["x-kubernetes-action"] != nil
		}
	}
	s.Reset()
	return s
}

// Reset forgets everything that was made and asked.
func (s *Standin) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.things, s.homes = map[string]*thing{}, map[*route]bool{}
	s.log, s.made, s.works, s.seen, s.place = nil, nil, nil, nil, nil
	s.google, s.ops, s.asked = map[string]*oneOfGoogle{}, nil, map[string]*before{}
	s.policies, s.meddles = map[string]*policy{}, 0
	s.losing, s.makes, s.clock, s.deny = false, 0, 0, Deny{}
}

// Losing loses the answer to the next request that makes something: the thing is
// there, and the connection ends before anybody hears of it.
func (s *Standin) Losing() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.losing = true
}

// Makes is how many things were made since the last Reset.
func (s *Standin) Makes() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.makes
}

// loses ends the connection if the request on its way has made something and
// its answer is to be lost.
func (s *Standin) loses(had int) {
	if s.losing && s.makes > had {
		s.losing = false
		panic(http.ErrAbortHandler)
	}
}

// Log is what was asked since the last Reset.
func (s *Standin) Log() []Exchange {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.log)
}

func (s *Standin) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	raw, _ := io.ReadAll(req.Body)
	e := Exchange{Method: req.Method, Path: req.URL.EscapedPath(), Type: req.Header.Get("Content-Type"), Body: string(raw)}
	if req.URL.RawQuery != "" {
		e.Path += "?" + req.URL.RawQuery
	}
	had := s.makes
	serve := s.serve
	if s.spec.bare {
		serve = s.serveGoogle
	}
	var answer any
	if !s.denies(&e) {
		answer = serve(w.Header(), req, raw, &e)
	}
	if e.Reason != "" && answer == nil {
		answer = map[string]any{"message": e.Text}
	}
	s.log = append(s.log, e)
	s.loses(had)
	if answer != nil {
		out, _ := json.Marshal(answer)
		e.Answer = string(out)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(e.Status)
		w.Write(out)
		s.log[len(s.log)-1] = e
	} else {
		w.WriteHeader(e.Status)
	}
}

func (s *Standin) serve(header http.Header, req *http.Request, raw []byte, e *Exchange) any {
	refuse := func(status int, reason Reason, format string, args ...any) any {
		e.Status, e.Reason, e.Text = status, reason, fmt.Sprintf(format, args...)
		return nil
	}
	for _, w := range s.works {
		if e.Path == w.at && req.Method == "GET" {
			return s.goes(w, header, e)
		}
	}
	r, values := s.spec.find(req.URL.EscapedPath())
	if r == nil {
		return refuse(404, Path, "the API has no such path")
	}
	o := r.ops[req.Method]
	if o == nil {
		return refuse(405, Path, "%s has no %s", r.template, req.Method)
	}
	for _, p := range o.params {
		switch {
		case p.in == "path" && p.raw && !s.Forgive[Path] && strings.Contains(strings.ToUpper(e.Path), "%2F"):
			return refuse(400, Path, "{%s} goes into the path as it is, and its slashes came escaped", p.name)
		case p.in == "query" && p.required && !req.URL.Query().Has(p.name) && !s.Forgive[Query]:
			return refuse(400, Query, "the query parameter %s is required", p.name)
		case p.in == "query" && req.URL.Query().Has(p.name) && !s.spec.allows(p, req.URL.Query().Get(p.name)):
			return refuse(400, Query, "the query parameter %s can't be %s", p.name, req.URL.Query().Get(p.name))
		case p.in == "header" && p.required && req.Header.Get(p.name) == "" && !s.Forgive[Header]:
			return refuse(400, Header, "the header %s is required", p.name)
		}
	}

	var body any
	merges := false
	if len(raw) == 0 && o.bodyRequired && !s.Forgive[NoBody] {
		return refuse(400, NoBody, "a body is required")
	}
	if len(raw) > 0 && len(o.bodies) > 0 {
		schema, ok := s.taken(o, e.Type)
		if !ok {
			return refuse(415, Media, "a body of type %s isn't taken, only %s", e.Type, strings.Join(sortedKeys(o.bodies), ", "))
		}
		dec := json.NewDecoder(strings.NewReader(string(raw)))
		dec.UseNumber()
		if err := dec.Decode(&body); err != nil {
			return refuse(400, Value, "the body is no JSON: %v", err)
		}
		merges = o.merges || e.Type == "application/merge-patch+json"
		s.merging = merges
		kept, wrong := s.weigh(s.spec.shape(schema), body, "", 0)
		wrong = slices.DeleteFunc(wrong, func(c complaint) bool {
			return s.Forgive[c.reason] || o.partial && c.reason == Missing
		})
		s.merging = false
		if len(wrong) > 0 {
			var all []string
			for _, c := range wrong {
				all = append(all, c.text)
			}
			return refuse(422, wrong[0].reason, "%s", strings.Join(all, "; "))
		}
		body = kept
	}
	sent, _ := body.(map[string]any)
	if list, ok := body.([]any); ok && s.spec.several(o) {
		if len(list) != 1 {
			return refuse(400, Other, "the list has %d things, and one was to be made", len(list))
		}
		sent, _ = list[0].(map[string]any)
	}

	address := s.address(r, values)
	t := s.things[address]
	if t == nil && s.Forgive[ID] && s.homes[r] {
		for _, one := range s.things {
			t = one // a type makes one thing at a time
		}
	}
	if t != nil && t.gone {
		t = nil
	}
	if t != nil && req.Method != "GET" && t.work != nil && t.work.asks != byNothing {
		return refuse(409, Waiting, "another operation on it is in progress")
	}
	if given := req.Header.Get("If-Match"); given != "" && given != "*" && t != nil && given != t.etag() {
		return refuse(412, Header, "the ETag is %s, and If-Match has %s", t.etag(), given)
	}
	if why := outdated(sent, t); why != "" && req.Method != "GET" {
		return refuse(409, Header, "%s", why)
	}
	if req.Header.Get("If-None-Match") == "*" && req.Method == "PUT" && t != nil {
		return refuse(412, Header, "there is something at this address, and If-None-Match has *")
	}
	switch {
	case req.Method == "GET" && t == nil && (r.template == "/user" || r.template == "/users/{username}"):
		// GitHub: whose login this is, and who somebody is.
		e.Status = o.status
		who, _ := s.spec.full(o.answer).(map[string]any)
		who["login"], who["type"] = cmp.Or(s.Login, octocat), "User"
		if name := values["username"]; name != "" {
			who["login"] = name
		}
		return who
	case req.Method == "GET":
		if t == nil {
			reason, text := Gone, "there is nothing at this address"
			if len(s.made) > 0 && s.things[address] == nil {
				reason, text = Other, "there is nothing at this address. "+strings.Join(s.made, " ")
				if s.homes[r] {
					reason = ID
				}
			}
			return refuse(404, reason, "%s", text)
		}
		show, w := *t, t.work
		if w != nil {
			if w.method != "DELETE" && w.before == nil && w.asks != byState {
				if w.asks == byNothing {
					w.done()
				}
				return refuse(404, Waiting, "the create goes on, and there is nothing to see yet")
			}
			e.Reason, e.Text = Waiting, "the delete goes on, and the thing is still there"
			if w.method != "DELETE" {
				e.Text = "the write goes on, and what is there isn't the end of it"
			}
			if w.before != nil {
				show.body = w.before
			}
		}
		s.seen, s.place = s.answer(o, &show, e), s.spec.place(o.answer, t.create)
		if r.guarded() {
			header.Set("ETag", t.etag())
		}
		if w != nil && (w.asks == byNothing || w.asks == byState) {
			w.done() // the next read shows the end
		}
		return s.seen
	case req.Method == "DELETE":
		if t == nil {
			return refuse(404, Gone, "there is nothing at this address")
		}
		if !s.begins(o, t, nil, header, req) {
			t.gone = true
		}
		return s.answer(o, t, e)
	case t != nil:
		next := sent
		if req.Method != "PUT" {
			next = merge(t.body, sent, merges)
		}
		if merges {
			// The spec of the create says what the thing can't be without. The API
			// has set by itself what an answer shows and no create had.
			_, wrong := s.check(s.spec.shape(t.create), next, "", 0)
			for _, c := range wrong {
				if c.reason != Missing {
					continue
				}
				at := strings.Split(strings.TrimSuffix(c.text, " is required"), ".")
				if has(sent, at) {
					return refuse(400, Null, "%s, and the null takes it out", c.text)
				}
				if s.shown(at) == nil {
					return refuse(400, Missing, "%s, and neither the thing nor the change has it", c.text)
				}
			}
		}
		next = maps.Clone(next)
		if at := s.fixed(t, t.body, next, sent); at != nil {
			return refuse(409, Fixed, "%s can't be changed after the create", strings.Join(at, "."))
		}
		if why := s.unapplied(t.body, next); why != "" {
			return refuse(409, Fixed, "%s", why)
		}
		was := *t
		t.out = taken(t.body, next, sent, t.out)
		t.body = next
		t.writes++
		s.moves(t, address, values)
		if s.begins(o, t, was.body, header, req) {
			was.work = t.work
			return s.answer(o, &was, e)
		}
		return s.answer(o, t, e)
	}

	homes := s.spec.makes(o)
	if len(homes) == 0 && req.Method == "PATCH" {
		return refuse(404, Gone, "there is nothing at this address")
	}
	if len(homes) > 0 && homes[0].route == r && s.madeByPost(o) {
		return refuse(404, Other, "there is nothing at this address, and this %s only changes what is there", o.method)
	}
	t = &thing{body: sent, create: s.spec.bodyOf(o)}
	if s.nullIsUnset {
		t.version, t.body = new(int), s.applies(sent)
	}
	fresh := true
	if len(homes) == 0 {
		s.made = append(s.made, fmt.Sprintf("%s %s makes nothing that is read at an address of its own.", o.method, r.template))
	}
	for i, h := range homes {
		at := maps.Clone(values)
		names := h.route.names()
		x := names[len(names)-1]
		if h.fill != nil {
			maps.Copy(at, s.mine(h.fill(sent)))
			if t.id == "" {
				t.id, t.name, t.fill = at[x], x, h.fill
			}
		} else {
			who := s.spec.identify(h.route, o)
			for name, path := range s.spec.beside(h.route, o) {
				if v := valueAt(sent, path); v != nil && fmt.Sprint(v) != at[name] {
					return refuse(400, Other, "%s is %v, and the address has %s", strings.Join(path, "."), v, at[name])
				}
			}
			id := s.newID(h.route, o, who, values[x], sent)
			at[x] = id
			if i == 0 || t.id == "" {
				t.id, t.name = id, x
			}
		}
		if s.homes[h.route] = true; t.home == nil {
			t.home = h.route
		}
		if had := s.things[s.address(h.route, at)]; o.method == "PUT" && had != nil && !had.gone {
			fresh = false // the same one again
		}
		s.things[s.address(h.route, at)] = t
		s.made = append(s.made, fmt.Sprintf("%s %s made a thing that is read at %s.", o.method, r.template, s.address(h.route, at)))
	}
	if fresh {
		s.makes++
	}
	s.begins(o, t, nil, header, req)
	return s.answer(o, t, e)
}

// begins says whether the work of an operation goes on after the answer. The
// answer then says where to ask, if it is an API that does.
func (s *Standin) begins(o *operation, t *thing, before map[string]any, header http.Header, req *http.Request) bool {
	// What is deleted in Kubernetes ends first, or has finalizers.
	lingers := o.method == "DELETE" && o.raw["x-kubernetes-action"] != nil
	if !o.goesOn && !lingers || s.Forgive[Waiting] {
		return false
	}
	w := &work{asks: o.asks, method: o.method, of: t, before: before}
	if w.asks == byStatus || w.asks == byLocation {
		w.at = fmt.Sprintf("/standin/operations/%d?api-version=1", len(s.works))
		name := map[progress]string{byStatus: "Azure-AsyncOperation", byLocation: "Location"}[w.asks]
		whole, _, _ := strings.Cut(req.RequestURI, "?")
		header.Set(name, "http://"+req.Host+strings.TrimSuffix(whole, req.URL.EscapedPath())+w.at)
		header.Set("X-Ms-Retry-After-Ms", "1")
		s.works = append(s.works, w)
	}
	t.work = w
	return true
}

// goes is the answer to the question how the work goes.
func (s *Standin) goes(w *work, header http.Header, e *Exchange) any {
	header.Set("X-Ms-Retry-After-Ms", "1")
	done := w.asked
	if w.asked = true; done {
		w.done()
	}
	switch {
	case w.asks == byStatus && done:
		e.Status = 200
		return map[string]any{"status": "Succeeded"}
	case w.asks == byStatus:
		e.Status = 200
		return map[string]any{"status": "InProgress"}
	case done:
		e.Status = 204
	default:
		e.Status = 202
	}
	return nil
}

// madeByPost says that the things at the path of an operation come from a POST to
// another one, and that it is for changing them. "Create or update" in its words
// says otherwise.
func (s *Standin) madeByPost(changes *operation) bool {
	item := changes.route
	if strings.Contains(strings.ToLower(text(changes.raw["summary"])), "create") {
		return false
	}
	for _, r := range s.spec.routes {
		if o := r.ops["POST"]; o != nil && r != item {
			if h := s.spec.makes(o); len(h) > 0 && h[0].route == item {
				return true
			}
		}
	}
	return false
}

// taken is the schema for a body of this type.
func (s *Standin) taken(o *operation, contentType string) (any, bool) {
	media, _, _ := mime.ParseMediaType(contentType)
	for _, m := range sortedKeys(o.bodies) {
		if plain, _, _ := strings.Cut(m, ";"); plain == media || plain == "*/*" {
			return o.bodies[m], true
		}
	}
	return s.spec.bodyOf(o), s.Forgive[Media]
}

// moves gives a thing with a new name its new address, as GitHub does for a
// repository that is renamed: "name: The name of the repository" in the PATCH.
// The real one keeps the old address too, and leads from there to the new one.
func (s *Standin) moves(t *thing, from string, values map[string]string) {
	if t.fill == nil {
		return
	}
	id := t.fill(t.body)[t.name]
	if id == "" || id == t.id {
		return
	}
	at := maps.Clone(values)
	at[t.name], t.id = id, id
	delete(s.things, from)
	s.things[s.address(t.home, at)] = t
}

// beside are the parents of a thing that its body has next to its name, as in the
// metadata of Kubernetes: "Namespace defines the space within which each name must
// be unique". It has to be the one of the address.
func (s *Spec) beside(item *route, create *operation) map[string][]string {
	who, body := s.identify(item, create), s.bodyOf(create)
	out := map[string][]string{}
	names := item.names()
	if who.giver != ByBody || len(who.inBody) < 2 {
		return out
	}
	for _, name := range names[:len(names)-1] {
		at := append(slices.Clone(who.inBody[:len(who.inBody)-1]), name)
		if sh, _ := s.at(body, at); sh != nil && sh.kind == "string" && !sh.readOnly {
			out[name] = at
		}
	}
	return out
}

func (s *Standin) address(r *route, values map[string]string) string {
	var out strings.Builder
	for _, p := range r.parts {
		if name, ok := whole(p); ok {
			if p = url.PathEscape(values[name]); r.raw[name] {
				p = values[name] // another route can lead to the same thing
			}
		}
		out.WriteString("/" + p)
	}
	if s.spec.fold {
		return strings.ToLower(out.String())
	}
	return out.String()
}

const newNumber, newUUID = "1001", "00000000-0000-4000-8000-000000001001"

// newID is the ID of a new thing.
func (s *Standin) newID(item *route, create *operation, who identity, inPath string, body map[string]any) string {
	switch who.giver {
	case ByAddress:
		return inPath
	case ByBody:
		var at any = body
		for _, name := range who.inBody {
			m, _ := at.(map[string]any)
			at = m[name]
		}
		if at != nil {
			return fmt.Sprint(at)
		}
	}
	if s.Forgive[ID] && s.Adopt != "" {
		return s.Adopt
	}
	return s.freshID(item, create)
}

func (s *Standin) freshID(item *route, create *operation) string {
	for _, o := range []*operation{create, item.ops["GET"]} {
		body := s.spec.bodyOf(create)
		if path := s.spec.whereID(o.answer, s.spec.place(o.answer, body), item); path != nil {
			if sh, _ := s.spec.at(o.answer, path); sh.format == "uuid" {
				return newUUID
			}
		}
	}
	return newNumber
}

// answer is what an operation says about a thing: everything that the spec has
// for the answer, with what was sent and the ID in it.
func (s *Standin) answer(o *operation, t *thing, e *Exchange) any {
	e.Status = o.status
	if o.answer == nil && s.Forgive[NoAnswer] && o.method != "DELETE" && t.home != nil {
		o = t.home.ops["GET"]
		e.Status = o.status
	}
	if o.answer == nil {
		return nil
	}
	out := s.spec.full(o.answer)
	place := s.spec.place(o.answer, t.create)
	if in, ok := out.(map[string]any); ok && s.spec.several(o) {
		for _, name := range sortedKeys(in) {
			// The one that was made is alone in the list of the answer.
			if list, _ := in[name].([]any); name != "errors" && name != "messages" && len(list) > 0 && len(asMap(list[0])) > 0 {
				one := s.spec.shape(s.spec.allProps(o.answer)[name]).items
				s.lay(asMap(list[0]), t.body, one)
				if id := s.spec.whereID(o.answer, place, t.home); t.id != "" && len(id) > 1 && id[0] == name {
					put(asMap(list[0]), id[1:], t.id)
				}
				in[name] = list[:1]
				return out
			}
		}
	}
	if m, ok := out.(map[string]any); ok {
		in, schema := m, o.answer
		for _, name := range place {
			schema = s.spec.allProps(schema)[name]
			next, ok := in[name].(map[string]any)
			if !ok {
				next = map[string]any{}
				in[name] = next
			}
			in = next
		}
		s.agree(in, schema, t.create)
		if t.home != nil {
			for _, method := range []string{"PATCH", "PUT"} {
				body := s.spec.bodyOf(t.home.ops[method])
				s.agree(in, schema, body)
				s.unmake(in, t.body, body)
			}
		}
		s.lay(in, t.body, schema)
		s.leaveOut(in, t.out, schema)
		s.state(in, schema, t)
		if t.home != nil && t.home.guarded() {
			for _, m := range []map[string]any{in, asMap(in["properties"])} {
				for _, name := range []string{"etag", "eTag"} {
					if m[name] != nil {
						m[name] = t.etag()
					}
				}
			}
		}
		if t.id != "" {
			if path := s.spec.whereID(o.answer, place, t.home); path != nil {
				sh, _ := s.spec.at(o.answer, path)
				var id any = t.id
				if sh.kind == "integer" || sh.kind == "number" {
					id = json.Number(t.id)
				}
				if in := s.spec.forgotten(path, t.home, t.create); in != nil {
					put(m, in, t.id)
				} else if _, err := json.Number(t.id).Float64(); err == nil || sh.kind == "string" {
					put(m, path, id)
				}
			}
		}
		s.lives(m, t)
		if len(place) > 0 && s.Forgive[Wrapper] {
			out = in
		}
	}
	if s.Forgive[Names] && s.Spell != nil {
		out = respell(out, s.Spell)
	}
	return out
}

// state sets the provisioningState of a thing. The made-up one can be any of
// its words.
func (s *Standin) state(in map[string]any, schema any, t *thing) {
	sh, props := s.spec.states(schema), asMap(in["properties"])
	if !s.spec.fold || sh == nil || props == nil {
		return
	}
	words := []string{"Succeeded", "Updating"}
	if sh.enum != nil {
		words = nil
	}
	for _, v := range sh.enum {
		words = append(words, text(v))
	}
	ends := func(word string) bool {
		return strings.EqualFold(word, "Succeeded") || strings.EqualFold(word, "Completed")
	}
	if i := slices.IndexFunc(words, func(w string) bool { return ends(w) == (t.work == nil) && !fails(w) }); i >= 0 {
		props["provisioningState"] = words[i]
	} else if i := slices.IndexFunc(words, func(w string) bool { return !fails(w) }); i >= 0 {
		props["provisioningState"] = words[i]
	}
}

func fails(word string) bool {
	return strings.EqualFold(word, "Failed") || strings.HasPrefix(strings.ToLower(word), "cancel")
}

// agree puts a value that a request can have in the place of a made-up one that
// it can't: an API that takes one of three words doesn't answer with a fourth.
// If the answer's own schema has other words, they stay.
func (s *Standin) agree(made any, answer, body any) {
	if body == nil || answer == nil {
		return
	}
	switch made := made.(type) {
	case []any:
		for _, e := range made {
			s.agree(e, s.spec.shape(answer).items, s.spec.shape(body).items)
		}
	case map[string]any:
		takes, shows := s.spec.allProps(body), s.spec.allProps(answer)
		for name, v := range made {
			if takes[name] == nil || shows[name] == nil {
				continue
			}
			if sh := s.spec.shape(takes[name]); sh.enum != nil {
				_, bad := s.check(sh, v, name, 0)
				plain := *s.spec.shape(shows[name])
				plain.readOnly = false
				if _, worse := s.check(&plain, first(sh), name, 0); len(bad) > 0 && len(worse) == 0 {
					made[name] = first(sh)
				}
				continue
			}
			if is := s.spec.shape(shows[name]); is.kind == "" && len(is.branches) == 0 && is.enum == nil {
				// The answer's own schema leaves it open, and only the request's says
				// what it is.
				if _, bad := s.check(s.spec.shape(takes[name]), v, name, 0); len(bad) > 0 {
					delete(made, name)
				}
				continue
			}
			s.agree(v, shows[name], takes[name])
		}
	}
}

// unmake takes out of an answer what nobody sent and what isn't whole for a
// request, like the members of a group without the name that a member has to have.
// The API has none of these by itself, and somebody who made one has said the name.
func (s *Standin) unmake(made, sent map[string]any, body any) {
	sh := s.spec.kindOfThing(s.spec.shape(body), made)
	for name, p := range s.spec.propsOf(sh, 0) {
		v, ps := made[name], s.spec.shape(p)
		if sent[name] != nil || sh.required[name] || ps.readOnly {
			if in, ok := v.(map[string]any); ok {
				s.unmake(in, asMap(sent[name]), p)
			}
			continue
		}
		switch in := v.(type) {
		case map[string]any:
			s.unmake(in, nil, p)
		case []any:
		default:
			continue
		}
		if _, wrong := s.check(ps, v, "", 0); slices.ContainsFunc(wrong, func(c complaint) bool { return c.reason == Missing }) {
			delete(made, name)
		}
	}
}

// lay puts what was sent over an answer, as far as the answer has it in the
// same form.
func (s *Standin) lay(over, sent map[string]any, schema any) {
	props := s.spec.allProps(schema)
	values := s.spec.shape(schema).values
	for name, v := range sent {
		p, ok := props[name]
		if !ok {
			if p = values; p == nil && len(props) > 0 {
				continue
			}
		}
		sh := s.spec.shape(p)
		if sh.writeOnly {
			if s.Mask != nil {
				over[name] = s.Mask
			}
			continue
		}
		if inner, ok := v.(map[string]any); ok && len(s.spec.allProps(p)) > 0 {
			under, ok := over[name].(map[string]any)
			if !ok {
				under = map[string]any{}
				over[name] = under
			}
			s.lay(under, inner, p)
			continue
		}
		plain := *sh
		plain.readOnly = false
		if _, wrong := s.check(&plain, v, name, 0); len(wrong) == 0 && v != nil {
			is := s.spec.known(clone(v), &plain)
			if m := asMap(is); m != nil && s.spec.bare && sh.values != nil {
				for _, e := range m {
					s.sets(asMap(e), sh.values)
				}
			}
			over[name] = is
		} else if v != nil {
			s.layIn(over, name, v, p)
		}
	}
}

// sets puts into an element of a map what only the API sets there.
func (s *Standin) sets(e map[string]any, schema any) {
	if e == nil {
		return
	}
	made := asMap(s.spec.full(schema))
	for name, p := range s.spec.allProps(schema) {
		if s.spec.shape(p).readOnly && e[name] == nil && made[name] != nil {
			e[name] = made[name]
		}
	}
}

// layIn is lay for something that the answer has in another form than it was
// sent. For the slug of a region, an API answers with the region that has it.
// For the elements of a list, it answers with more about each one.
func (s *Standin) layIn(over map[string]any, name string, v any, p any) {
	switch v := v.(type) {
	case []any:
		made, _ := over[name].([]any)
		items := s.spec.shape(p).items
		if len(made) == 0 || items == nil || len(s.spec.allProps(items)) == 0 {
			return
		}
		out := make([]any, len(v))
		for i, e := range v {
			in := map[string]any{"": clone(made[0])}
			if one := asMap(e); one != nil {
				s.lay(asMap(in[""]), one, items)
			} else {
				s.layIn(in, "", e, items)
			}
			out[i] = in[""]
		}
		over[name] = out
	case map[string]any:
	default:
		made, ok := over[name].(map[string]any)
		if !ok {
			return
		}
		props := s.spec.allProps(p)
		for _, known := range []string{"slug", "id", "uuid", "login", "name"} {
			if props[known] == nil {
				continue
			}
			is := *s.spec.shape(props[known])
			is.readOnly = false
			if _, wrong := s.check(&is, v, known, 0); len(wrong) == 0 {
				made[known] = v
				return
			}
		}
	}
}

// merge is old with a change in it. In a merge patch (RFC 7386) a null takes a
// property out.
func merge(old, change map[string]any, nulls bool) map[string]any {
	out := maps.Clone(old)
	if out == nil {
		out = map[string]any{}
	}
	for k, v := range change {
		inner, ok := v.(map[string]any)
		under, had := out[k].(map[string]any)
		switch {
		case v == nil && nulls:
			delete(out, k)
		case ok && (had || nulls):
			out[k] = merge(under, inner, nulls)
		default:
			out[k] = v
		}
	}
	return out
}

// has says whether there is something at a path, be it a null.
func has(m map[string]any, path []string) bool {
	for _, name := range path[:len(path)-1] {
		m, _ = m[name].(map[string]any)
	}
	_, ok := m[path[len(path)-1]]
	return ok
}

// taken adds to out what a write took out: what was there and isn't any more,
// and what the write has a null for. What is there again is no longer in it.
func taken(was, is, sent, out map[string]any) map[string]any {
	next := map[string]any{}
	for _, m := range []map[string]any{out, was, sent} {
		for k := range m {
			a, _ := was[k].(map[string]any)
			b, _ := sent[k].(map[string]any)
			o, _ := out[k].(map[string]any)
			_, told := sent[k]
			_, before := out[k]
			in, isMap := is[k].(map[string]any)
			switch {
			case isMap:
				if deeper := taken(a, in, b, o); len(deeper) > 0 {
					next[k] = deeper
				}
			case is[k] == nil && (was[k] != nil || before || told && sent[k] == nil):
				next[k] = nil
			}
		}
	}
	return next
}

// fixed is the path of the first property that a change has another value for
// and that only a create can set. One that a PUT leaves out stays as it is. What
// was never sent has the value that the API shows for it.
func (s *Standin) fixed(t *thing, was, is, sent map[string]any) []string {
	marks, seen := []any{t.create}, map[string]any{}
	if t.home != nil {
		get := t.home.ops["GET"]
		place := s.spec.place(get.answer, t.create)
		if seen, _ = s.answer(get, t, &Exchange{}).(map[string]any); len(place) > 0 && !s.Forgive[Wrapper] {
			seen, _ = valueAt(seen, place).(map[string]any)
		}
		marks = append(marks, s.spec.thingIn(get, place), s.spec.bodyOf(t.home.ops["PATCH"]), s.spec.bodyOf(t.home.ops["PUT"]))
	}
	return s.fixedIn(marks, seen, was, is, sent)
}

// fixedIn is fixed with the schemas that can say so, the first of which has every
// property, and with what an answer shows now.
func (s *Standin) fixedIn(marks []any, seen, was, is, sent map[string]any) []string {
	// marks go down together with the values. A type with a hundred kinds takes
	// too long if each property is looked up from the top.
	var walk func(was, is, sent map[string]any, marks []any, at []string) []string
	walk = func(was, is, sent map[string]any, marks []any, at []string) []string {
		props := make([]map[string]any, len(marks))
		for i, schema := range marks {
			props[i] = s.spec.allProps(schema)
		}
		for _, name := range sortedKeys(props[0]) {
			here := append(slices.Clone(at), name)
			a, b := was[name], is[name]
			below := make([]any, len(marks))
			for i := range marks {
				below[i] = props[i][name]
			}
			if !s.spec.onlyCreated(nil, below) {
				if y, ok := b.(map[string]any); ok && len(here) < deepest {
					y = maps.Clone(y)
					is[name] = y
					x, _ := a.(map[string]any)
					z, _ := sent[name].(map[string]any)
					if deeper := walk(x, y, z, below, here); deeper != nil {
						return deeper
					}
				}
				continue
			}
			if a == nil {
				a = valueAt(seen, here)
			}
			null, told := sent[name]
			switch {
			case b != nil && !as(b, a, valueAt(seen, here)), a != nil && told && null == nil:
				return here
			case was[name] != nil && b == nil:
				is[name] = a
			}
		}
		return nil
	}
	return walk(was, is, sent, marks, nil)
}

// as says that a value which can't be changed is sent as it is: everything in it
// is what the create had, or what an answer shows. A client that read a thing
// and sends it back changes nothing, though the create didn't have what the API
// set by itself, and though the client leaves out what only the API can set.
func as(sent, had, seen any) bool {
	switch sent := sent.(type) {
	case map[string]any:
		had, _ := had.(map[string]any)
		seen, _ := seen.(map[string]any)
		if had == nil && seen == nil {
			return false
		}
		for name, v := range sent {
			if !as(v, had[name], seen[name]) {
				return false
			}
		}
		return true
	case []any:
		a, _ := had.([]any)
		b, _ := seen.([]any)
		if len(a) != len(sent) && len(b) != len(sent) {
			return false
		}
		at := func(list []any, i int) any {
			if len(list) != len(sent) {
				return nil
			}
			return list[i]
		}
		for i, v := range sent {
			if !as(v, at(a, i), at(b, i)) {
				return false
			}
		}
		return true
	}
	if had == nil {
		had = seen
	}
	x, _ := json.Marshal(had)
	y, _ := json.Marshal(sent)
	return string(x) == string(y)
}

// leaveOut takes what was taken out of an answer, which has everything that
// the spec knows. What has a default gets it.
func (s *Standin) leaveOut(from, out map[string]any, schema any) {
	props := s.spec.allProps(schema)
	for k, v := range out {
		if deeper, ok := v.(map[string]any); ok {
			if in, ok := from[k].(map[string]any); ok {
				s.leaveOut(in, deeper, props[k])
			}
			continue
		}
		delete(from, k)
		if d := s.spec.shape(props[k]).defaultTo; d != nil {
			from[k] = d
		}
	}
}

func put(m map[string]any, path []string, v any) {
	for _, name := range path[:len(path)-1] {
		if list, _ := m[name].([]any); len(list) > 0 && asMap(list[0]) != nil {
			m = asMap(list[0])
			continue
		}
		in, ok := m[name].(map[string]any)
		if !ok {
			in = map[string]any{}
			m[name] = in
		}
		m = in
	}
	m[path[len(path)-1]] = v
}

func respell(v any, spell func(string) string) any {
	switch v := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, e := range v {
			out[spell(k)] = respell(e, spell)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, e := range v {
			out[i] = respell(e, spell)
		}
		return out
	}
	return v
}

func unescape(part string) string {
	if out, err := url.PathUnescape(part); err == nil {
		return out
	}
	return part
}
