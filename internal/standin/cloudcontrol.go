package standin

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
)

// CloudControl is a stand-in for AWS Cloud Control, which has one protocol for
// every resource type of CloudFormation. What it does comes from its
// documentation:
//
//   - DesiredState, PatchDocument and Properties are JSON inside a string:
//     https://docs.aws.amazon.com/cloudcontrolapi/latest/userguide/resource-operations-create.html
//   - A create, an update and a delete only start. They answer with a
//     ProgressEvent, and GetResourceRequestStatus says when it is done:
//     https://docs.aws.amazon.com/cloudcontrolapi/latest/userguide/resource-operations-manage-requests.html
//   - An identifier with several parts is joined with |, in the order of the
//     schema's primaryIdentifier:
//     https://docs.aws.amazon.com/cloudcontrolapi/latest/userguide/resource-identifier.html
//   - A patch can't change a createOnlyProperty, and no request has a
//     readOnlyProperty. A read doesn't show a writeOnlyProperty. handlers has
//     the operations of a type:
//     https://docs.aws.amazon.com/cloudformation-cli/latest/userguide/resource-type-schema.html
//     Snapshots up to v4.0.0 have no handlers, no writeOnlyProperties and no
//     additionalProperties. For those every type has every operation, a read
//     shows all, and an object with properties takes no others.
//   - A patch is applied to what a read shows. So a writeOnlyProperty only takes
//     an add, and one that is a createOnlyProperty too can't be in a patch at
//     all. Two people have the answers of AWS to that:
//     https://github.com/hashicorp/terraform-provider-aws/issues/50629
//     https://github.com/go-to-k/cdkd/issues/4423
//
// What isn't documented is what a type does in an update without a
// writeOnlyProperty that it had. Here it keeps the value if the patch doesn't
// touch the property that it is in. If the patch does, what it has counts: the
// second link has an answer of AWS that says so for a required one.
type CloudControl struct {
	types map[string]*Controlled
}

// Controlled is one resource type in Cloud Control. It has its own log.
type Controlled struct {
	Standin
	name                 string
	identifier           []string
	readOnly, createOnly map[string]bool
	writeOnly            map[string]bool
	handlers             map[string]any // nil if the snapshot doesn't say
	schema               map[string]any

	model   map[string]any // what there is
	had     map[string]any // what there was at the last read, shown or not
	id      string
	pending *pending
	token   string // of the last create
}

type pending struct {
	op    string
	polls int
	then  func()
}

// NewCloudControl reads the raw_spec of a CloudFormation member.
func NewCloudControl(raw []byte) (*CloudControl, error) {
	var all map[string]json.RawMessage
	if err := json.Unmarshal(raw, &all); err != nil {
		return nil, fmt.Errorf("read spec: %w", err)
	}
	c := &CloudControl{types: map[string]*Controlled{}}
	for name := range all {
		dec := json.NewDecoder(strings.NewReader(string(all[name])))
		dec.UseNumber()
		t := &Controlled{name: name}
		if err := dec.Decode(&t.schema); err != nil {
			return nil, fmt.Errorf("read %s: %w", name, err)
		}
		t.schema = asMap(filled(t.schema))
		t.spec = &Spec{doc: t.schema, shapes: map[string]*shape{}, marked: true}
		t.readOnly, t.createOnly = pointers(t.schema["readOnlyProperties"]), pointers(t.schema["createOnlyProperties"])
		for _, path := range byServer(name) {
			t.readOnly[strings.ReplaceAll(path, ".", "/")] = true
		}
		t.writeOnly, t.handlers = pointers(t.schema["writeOnlyProperties"]), asMap(t.schema["handlers"])
		for _, p := range list(t.schema["primaryIdentifier"]) {
			t.identifier = append(t.identifier, strings.TrimPrefix(text(p), "/properties/"))
		}
		if t.handlers == nil {
			t.close(t.schema)
			for _, d := range sortedKeys(asMap(t.schema["definitions"])) {
				t.close(asMap(t.schema["definitions"])[d])
			}
		}
		for _, p := range sortedKeys(t.readOnly) {
			t.schema = t.mark(t.schema, strings.Split(p, "/"), "readOnly")
		}
		for _, p := range sortedKeys(t.createOnly) {
			t.schema = t.mark(t.schema, strings.Split(p, "/"), "createOnly")
		}
		for _, p := range sortedKeys(t.writeOnly) {
			t.schema = t.mark(t.schema, strings.Split(p, "/"), "writeOnly")
		}
		t.schema = map[string]any{"type": "object", "properties": t.schema["properties"], "required": t.schema["required"], "additionalProperties": false}
		t.Reset()
		c.types[name] = t
	}
	return c, nil
}

// filled is a schema without the fields that are empty. A snapshot writes
// all of them out, a $ref to nothing included.
func filled(v any) any {
	if l, ok := v.([]any); ok {
		out := make([]any, len(l))
		for i, e := range l {
			out[i] = filled(e)
		}
		return out
	}
	m, ok := v.(map[string]any)
	if !ok {
		return v
	}
	out := map[string]any{}
	for k, e := range m {
		if e != nil && e != "" {
			out[k] = filled(e)
		}
	}
	return out
}

// Type is the part for one resource type, or nil.
func (c *CloudControl) Type(name string) *Controlled { return c.types[name] }

func asMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func pointers(v any) map[string]bool {
	out := map[string]bool{}
	for _, p := range list(v) {
		out[strings.TrimPrefix(text(p), "/properties/")] = true
	}
	return out
}

// close makes every object with properties refuse others.
func (t *Controlled) close(v any) {
	m := asMap(v)
	if props := asMap(m["properties"]); len(props) > 0 {
		m["additionalProperties"] = false
		for _, p := range props {
			t.close(p)
		}
	}
	if m["items"] != nil {
		t.close(m["items"])
	}
}

// mark is the schema with one more word on the property at path. What is on the
// way there is copied, because another property can have the same definition.
func (t *Controlled) mark(schema any, path []string, word string) map[string]any {
	m := maps.Clone(t.spec.follow(schema))
	if len(path) == 0 {
		m[word] = true
		return m
	}
	props := asMap(m["properties"])
	switch {
	case props[path[0]] != nil:
		props = maps.Clone(props)
		props[path[0]] = t.mark(props[path[0]], path[1:], word)
		m["properties"] = props
	case (path[0] == "*" || path[0] == "items") && m["items"] != nil:
		m["items"] = t.mark(m["items"], path[1:], word)
	case path[0] == "properties" && len(path) > 1:
		return t.mark(m, path[1:], word)
	}
	for _, kind := range []string{"oneOf", "anyOf", "allOf"} {
		if m[kind] != nil {
			var branches []any
			for _, b := range list(m[kind]) {
				branches = append(branches, t.mark(b, path, word))
			}
			m[kind] = branches
		}
	}
	return m
}

// at has every value at a path of the schema, by where it is.
func at(v any, path []string, where string, out map[string]any) {
	if len(path) == 0 {
		if v != nil {
			out[where] = v
		}
		return
	}
	switch v := v.(type) {
	case []any:
		if path[0] == "*" || path[0] == "items" {
			path = path[1:]
		}
		for i, e := range v {
			at(e, path, fmt.Sprintf("%s.%d", where, i), out)
		}
	case map[string]any:
		if path[0] == "properties" && v["properties"] == nil {
			path = path[1:]
		}
		at(v[path[0]], path[1:], strings.TrimPrefix(where+"."+path[0], "."), out)
	}
}

// only is the first property in a request that is only for reading.
func (t *Controlled) only(sent any) string {
	for _, p := range sortedKeys(t.readOnly) {
		found := map[string]any{}
		if at(sent, strings.Split(p, "/"), "", found); len(found) > 0 {
			return p
		}
	}
	return ""
}

// shown is what a read shows of the thing.
func (t *Controlled) shown() map[string]any {
	out := asMap(clone(t.model))
	for _, p := range sortedKeys(t.writeOnly) {
		hide(out, strings.Split(p, "/"))
	}
	return out
}

// hide takes out what is at the path, and an object that has nothing left.
func hide(v any, path []string) {
	if len(path) == 0 {
		return
	}
	switch v := v.(type) {
	case []any:
		if path[0] == "*" || path[0] == "items" {
			path = path[1:]
		}
		for _, e := range v {
			hide(e, path)
		}
	case map[string]any:
		if path[0] == "properties" && v["properties"] == nil {
			path = path[1:]
		}
		if len(path) == 1 {
			delete(v, path[0])
			return
		}
		hide(v[path[0]], path[1:])
		if in, ok := v[path[0]].(map[string]any); ok && len(in) == 0 {
			delete(v, path[0])
		}
	}
}

// fixedAndHidden are the writeOnlyProperties that a change can't have.
func (t *Controlled) fixedAndHidden() map[string]bool {
	out := map[string]bool{}
	for p := range t.writeOnly {
		for c := range t.createOnly {
			if strings.HasPrefix(p+"/", c+"/") {
				out[p] = true
			}
		}
	}
	return out
}

// unsendable says whether no patch can have the value: a part of it is required,
// and is both a createOnlyProperty and in a writeOnlyProperty. With it AWS says
// that it can't be changed, and without it that it is missing.
func (t *Controlled) unsendable(name string, v any) bool {
	for p := range t.createOnly {
		parts, found := strings.Split(p, "/"), map[string]any{}
		if parts[0] != name || len(parts) == 1 || t.hides(parts, nil) == "" {
			continue
		}
		if at(v, parts[1:], "", found); len(found) == 0 {
			continue
		}
		in := clone(v)
		hide(in, parts[1:])
		if _, wrong := t.check(t.spec.shape(asMap(t.schema["properties"])[name]), in, name, 1); len(wrong) > 0 {
			return true
		}
	}
	return false
}

// hides is the writeOnlyProperty that is at the path, or around it, or in the
// value for it.
func (t *Controlled) hides(path []string, value any) string {
	for _, p := range sortedKeys(t.writeOnly) {
		parts, found := strings.Split(p, "/"), map[string]any{}
		if n := len(path); len(parts) > n && slices.Equal(parts[:n], path) {
			at(value, parts[n:], "", found)
		}
		if len(found) > 0 || len(parts) <= len(path) && slices.Equal(path[:len(parts)], parts) {
			return p
		}
	}
	return ""
}

// has says whether AWS has the operation for the type.
func (t *Controlled) has(op string) bool {
	_, ok := t.handlers[strings.Replace(strings.ToLower(op), "get", "read", 1)]
	return ok || t.handlers == nil
}

// again gives back what has gone out of something that was sent, and that nobody
// can send: what only the API sets, or what is fixed and isn't shown.
func (t *Controlled) again(from map[string]any, paths map[string]bool) {
	for p := range paths {
		had := map[string]any{}
		at(from, strings.Split(p, "/"), "", had)
		for where, v := range had {
			path := strings.Split(where, ".")
			var in any = t.model
			for _, name := range path[:len(path)-1] {
				switch x := in.(type) {
				case map[string]any:
					in = x[name]
				case []any:
					if i, err := strconv.Atoi(name); err != nil || i >= len(x) {
						in = nil
					} else {
						in = x[i]
					}
				}
			}
			if m := asMap(in); m != nil && m[path[len(path)-1]] == nil {
				m[path[len(path)-1]] = v
			}
		}
	}
}

// Reset forgets what was made and asked.
func (t *Controlled) Reset() {
	t.Standin.Reset()
	t.model, t.had, t.id, t.pending, t.token = nil, nil, "", nil, ""
}

// Smallest is the smallest valid desired state. The method and the paths have
// no meaning here.
func (t *Controlled) Smallest(_, _, _ string) (Input, error) {
	in := Input{Made: true, Giver: ByAPI, Param: "Identifier"}
	if in.Body = asMap(t.spec.smallest(t.schema)); in.Body == nil {
		in.Body = map[string]any{}
	}
	return in, nil
}

// Shows says whether the thing had this value at the last read. A value that
// AWS never shows counts too.
func (t *Controlled) Shows(c Change) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := valueAt(t.had, c.Path)
	a, _ := json.Marshal(now)
	b, _ := json.Marshal(c.Value)
	return now != nil && string(a) == string(b)
}

// Fullest is a desired state with everything that a user can set, the tags
// included. Of a oneOf it has the first branch. Two properties that AWS doesn't
// take together are both in it if only the documentation says so.
func (t *Controlled) Fullest(_, _, _ string) (Input, error) {
	in := Input{Made: true, Giver: ByAPI, Param: "Identifier"}
	in.Body = asMap(t.spec.fullest(t.schema))
	return in, nil
}

// Changes are the properties that an update can change. What a read doesn't
// show is last.
func (t *Controlled) Changes(_ string, in Input) ([]Change, Reason) {
	t.mu.Lock()
	defer t.mu.Unlock()
	var sent, rest, hidden []Change
	open := false
	props := asMap(t.schema["properties"])
	if !t.has("update") {
		return nil, Path
	}
	for _, name := range sortedKeys(props) {
		sh := t.spec.shape(props[name])
		if sh.readOnly || sh.createOnly || slices.Contains(t.identifier, name) {
			continue
		}
		open = true
		var v any
		if now := t.had[name]; now != nil {
			v = another(t.spec, sh, now)
		} else if t.writeOnly[name] {
			v = t.spec.smallest(props[name])
		}
		if v == nil || t.unsendable(name, v) {
			continue
		}
		if _, wrong := t.check(sh, v, name, 1); len(wrong) > 0 {
			continue // it lacks a value that was never sent and isn't shown
		}
		if t.writeOnly[name] {
			hidden = append(hidden, Change{[]string{name}, v})
		} else if in.Body[name] != nil {
			sent = append(sent, Change{[]string{name}, v})
		} else {
			rest = append(rest, Change{[]string{name}, v})
		}
	}
	switch all := slices.Concat(sent, rest, hidden); {
	case !open:
		return nil, Path
	case len(all) == 0:
		return nil, Missing
	default:
		return all, ""
	}
}

func (c *CloudControl) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	raw, _ := io.ReadAll(req.Body)
	var in map[string]string
	bad := json.Unmarshal(raw, &in)
	name := in["TypeName"]
	if name == "" {
		name, _, _ = strings.Cut(in["RequestToken"], " ")
	}
	t := c.types[name]
	if t == nil {
		http.Error(w, `{"__type":"TypeNotFoundException","message":"no type `+name+`"}`, 400)
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	action, ok := strings.CutPrefix(req.Header.Get("X-Amz-Target"), "CloudApiService.")
	e := Exchange{Method: req.Method, Path: req.URL.Path + " " + action, Type: req.Header.Get("Content-Type"), Body: string(raw), Status: 200}
	var answer any
	had := t.makes
	switch {
	case t.denies(&e):
		answer = map[string]any{"__type": "com.amazon.coral.service#AccessDeniedException", "message": e.Text}
	case !ok || req.Method != "POST" || req.URL.Path != "/":
		answer = e.refuse("UnknownOperationException", Path, "a request is a POST to / with X-Amz-Target CloudApiService.<action>")
	case e.Type != "application/x-amz-json-1.0":
		answer = e.refuse("SerializationException", Media, "the type is application/x-amz-json-1.0")
	case bad != nil:
		answer = e.refuse("SerializationException", Value, "every member is a string: %v", bad)
	default:
		answer = t.do(action, in, &e)
	}
	out, _ := json.Marshal(answer)
	e.Answer = string(out)
	t.log = append(t.log, e)
	t.loses(had)
	w.Header().Set("Content-Type", "application/x-amz-json-1.0")
	w.WriteHeader(e.Status)
	w.Write(out)
}

// refuse is an error as this API writes one.
func (e *Exchange) refuse(kind string, reason Reason, format string, args ...any) any {
	e.Status, e.Reason, e.Text = 400, reason, fmt.Sprintf(format, args...)
	return map[string]any{"__type": "com.amazon.cloudapiservice#" + kind, "message": e.Text}
}

func (t *Controlled) do(action string, in map[string]string, e *Exchange) any {
	starts := func(op string, then func()) any {
		t.pending = &pending{op: op, polls: 1, then: then}
		return t.progress("IN_PROGRESS")
	}
	if action != "CreateResource" && action != "GetResourceRequestStatus" && (t.model == nil || in["Identifier"] != t.id) {
		return e.refuse("ResourceNotFoundException", Gone, "there is no %s with the identifier %q", t.name, in["Identifier"])
	}
	if op, ok := strings.CutSuffix(action, "Resource"); ok && !t.has(op) {
		return e.refuse("UnsupportedActionException", Path, "%s has no %s", t.name, op)
	}
	switch action {
	case "CreateResource":
		if token := in["ClientToken"]; token != "" && token == t.token && t.pending != nil {
			return t.progress("IN_PROGRESS")
		}
		var state any
		if err := decode(in["DesiredState"], &state); err != nil {
			return e.refuse("InvalidRequestException", Value, "DesiredState: %v", err)
		}
		if p := t.only(state); p != "" {
			return e.refuse("InvalidRequestException", Unknown, "%s is only for reading", p)
		}
		kept, wrong := t.check(t.spec.shape(t.schema), state, "", 0)
		if len(wrong) > 0 {
			return e.refuse("InvalidRequestException", wrong[0].reason, "%s", wrong[0].text)
		}
		t.token = in["ClientToken"]
		t.makes++
		return starts("CREATE", func() { t.make(asMap(kept)) })
	case "GetResource":
		out, _ := json.Marshal(t.shown())
		t.seen, t.had = clone(t.shown()), asMap(clone(t.model))
		if t.pending != nil && t.pending.then != nil {
			e.Reason, e.Text = Waiting, "the "+t.pending.op+" goes on"
		}
		return map[string]any{"TypeName": t.name, "ResourceDescription": map[string]any{"Identifier": t.id, "Properties": string(out)}}
	case "UpdateResource":
		next, touched := t.shown(), map[string]bool{}
		var ops []struct {
			Op, Path string
			Value    any
		}
		if err := decode(in["PatchDocument"], &ops); err != nil {
			return e.refuse("InvalidRequestException", Value, "PatchDocument: %v", err)
		}
		if len(ops) == 0 {
			// A patch is an array of operations (RFC 6902), and null isn't one.
			// Whether the real API refuses an empty array wasn't tried. Either
			// way nothing would change.
			return e.refuse("InvalidRequestException", Unsent, "the PatchDocument is %s, so there is nothing to change", in["PatchDocument"])
		}
		for _, op := range ops {
			path := strings.Split(strings.TrimPrefix(op.Path, "/"), "/")
			if p := t.only(map[string]any{path[0]: op.Value}); p != "" || t.readOnly[path[0]] {
				return e.refuse("NotUpdatableException", Unknown, "%s is only for reading", cmp.Or(p, path[0]))
			}
			if p := t.hides(path, op.Value); p != "" && op.Op != "add" {
				return e.refuse("ValidationException", Value, "Invalid patch update: writeOnlyProperties [/%s] can only be updated using 'add' operation", p)
			}
			touched[path[0]] = true
			if err := patch(next, op.Op, path, op.Value); err != nil {
				return e.refuse("InvalidRequestException", Value, "%s %s: %v", op.Op, op.Path, err)
			}
		}
		for p := range t.createOnly {
			was, is := map[string]any{}, map[string]any{}
			at(t.shown(), strings.Split(p, "/"), "", was)
			at(next, strings.Split(p, "/"), "", is)
			if a, b := fmt.Sprint(was), fmt.Sprint(is); a != b {
				return e.refuse("NotUpdatableException", Unknown, "%s can't be changed", p)
			}
		}
		for name, v := range t.model {
			if !touched[name] {
				next[name] = v
			}
		}
		all := t.spec.shape(t.schema)
		for _, name := range sortedKeys(touched) {
			if next[name] == nil && all.required[name] {
				return e.refuse("InvalidRequestException", Missing, "%s is required", name)
			}
			if next[name] == nil {
				continue
			}
			if _, wrong := t.check(t.spec.shape(all.props[name]), next[name], name, 1); len(wrong) > 0 {
				return e.refuse("InvalidRequestException", wrong[0].reason, "%s", wrong[0].text)
			}
		}
		return starts("UPDATE", func() {
			before := t.model
			t.model = next
			t.again(before, t.readOnly)
			t.again(before, t.createOnly)
			t.again(before, t.fixedAndHidden())
		})
	case "DeleteResource":
		return starts("DELETE", func() { t.model = nil })
	case "GetResourceRequestStatus":
		if t.pending == nil {
			return e.refuse("RequestTokenNotFoundException", Gone, "there is no such request")
		}
		if t.pending.polls > 0 {
			t.pending.polls--
			return t.progress("IN_PROGRESS")
		}
		if t.pending.then != nil {
			t.pending.then()
			t.pending.then = nil
		}
		return t.progress("SUCCESS")
	}
	return e.refuse("UnknownOperationException", Path, "there is no action %s", action)
}

func (t *Controlled) progress(status string) any {
	event := map[string]any{"TypeName": t.name, "RequestToken": t.name + " " + t.pending.op, "Operation": t.pending.op, "OperationStatus": status}
	if status == "SUCCESS" {
		event["Identifier"] = t.id
	}
	return map[string]any{"ProgressEvent": event}
}

// make is what is there after a create: what was sent, and a value for all the
// rest that the schema has.
func (t *Controlled) make(sent map[string]any) {
	t.model = asMap(t.spec.full(t.schema))
	all := asMap(clone(t.model))
	maps.Copy(t.model, sent)
	t.again(all, t.readOnly)
	var parts []string
	for _, name := range t.identifier {
		path := strings.Split(name, "/")
		if sh, _ := t.spec.at(t.schema, path); t.readOnly[name] && sh.kind == "string" {
			put(t.model, path, strings.ToLower(path[len(path)-1])+"-"+newNumber)
		} else if t.readOnly[name] {
			put(t.model, path, json.Number(newNumber))
		}
		parts = append(parts, fmt.Sprint(valueAt(t.model, path)))
	}
	t.id = strings.Join(parts, "|")
}

func decode(raw string, into any) error {
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	return dec.Decode(into)
}

func clone(v any) any {
	raw, _ := json.Marshal(v)
	var out any
	_ = decode(string(raw), &out)
	return out
}

// patch is one operation of RFC 6902 on an object. Cloud Control takes add,
// remove and replace here, and test, move and copy aren't needed.
func patch(in any, op string, path []string, v any) error {
	name := strings.NewReplacer("~1", "/", "~0", "~").Replace(path[0])
	switch in := in.(type) {
	case map[string]any:
		_, had := in[name]
		if len(path) > 1 {
			return patch(in[name], op, path[1:], v)
		}
		switch {
		case op != "add" && !had:
			return fmt.Errorf("there is nothing to %s", op)
		case op == "remove":
			delete(in, name)
		case op == "add" || op == "replace":
			in[name] = v
		default:
			return fmt.Errorf("unknown operation %s", op)
		}
		return nil
	case []any:
		i, err := strconv.Atoi(name)
		if err != nil || i < 0 || i >= len(in) {
			return fmt.Errorf("there is no element %s", name)
		}
		if len(path) > 1 {
			return patch(in[i], op, path[1:], v)
		}
		if op == "replace" {
			in[i] = v
			return nil
		}
		return fmt.Errorf("the stand-in can't %s an element", op)
	}
	return fmt.Errorf("there is nothing at %s", name)
}
