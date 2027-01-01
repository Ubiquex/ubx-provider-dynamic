package dynserver

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/ubiquex/ubx-provider-dynamic/internal/discoverydoc"
	"github.com/ubiquex/ubx-provider-dynamic/internal/names"
	"github.com/ubiquex/ubx-provider-dynamic/internal/resourcemap"
	"github.com/ubiquex/ubx-provider-dynamic/internal/restexec"
	uschema "github.com/ubiquex/ubx-provider-dynamic/internal/schema"
	"github.com/ubiquex/ubx-provider-dynamic/internal/unsent"
)

// This file sends the changes of Google. discoverydoc.Change says how an API wants
// to hear one.

// how is the way that a write says a change, or nil for every other provider.
func (w *write) how() *discoverydoc.Change { return discoverydoc.OwnOf(w.op).Change }

// says is the request for a change, or what it has no way to say. The body is made
// later, from a fresh read.
func (c *change) says(w *write) (cannot []string) {
	how := w.how()
	cannot = c.beyond(w)
	switch {
	case how.Under != "":
		for _, p := range slices.Concat(c.out, c.other) {
			if len(p) < 2 {
				cannot = append(cannot, p[0])
			}
		}
	case how.Replaces: // see whole
		for _, p := range c.out {
			if n := at(c.rt.Names, p); n != nil && (n.WriteOnly || n.Children.Hides() && names.OnlyHidden(valueAt(c.was, p), n.Children)) {
				cannot = append(cannot, strings.Join(p, "."))
			}
		}
	}
	for _, part := range how.Each {
		// A request has the new value, and one without it says nothing. Only an
		// object around the value can have nothing in it.
		if c.touches(part) && part.Wrap == "" && valueAt(c.is, attrs(part.Of)) == nil {
			cannot = append(cannot, strings.Join(attrs(part.Of), "."))
		}
	}
	slices.Sort(cannot)
	return slices.Compact(cannot)
}

// attrs are the names of the attributes for a path of the API.
func attrs(path []string) []string {
	out := make([]string, len(path))
	for i, name := range path {
		out[i] = uschema.ToSnakeCase(name)
	}
	return out
}

// touches is whether a change is about a part.
func (c *change) touches(part discoverydoc.Part) bool {
	path := attrs(part.Of)
	n := at(c.rt.Names, path)
	return n != nil && !n.ReadOnly && !same(valueAt(c.was, path), valueAt(c.is, path), n.Children)
}

// takenOut is the plan of a change with a null for what it takes out. The engine
// removes the key of a value that is taken out, and for an attribute that the
// provider can decide too, a key that is missing goes over the wire as unknown.
// Everything else has the value that was read, so what isn't known and had one is
// what the approver saw going away.
func (rt *ResourceType) takenOut(prior, planned tftypes.Value) (tftypes.Value, error) {
	if !discoverydoc.Is(rt.ReadOperation) {
		return planned, nil
	}
	var was, is map[string]tftypes.Value
	if err := errors.Join(prior.As(&was), planned.As(&is)); err != nil {
		return planned, fmt.Errorf("decode the states of a change: %w", err)
	}
	is = maps.Clone(is)
	for attr, v := range is {
		if n := rt.Names[attr]; n != nil && !n.ReadOnly && !v.IsKnown() && !was[attr].IsNull() {
			is[attr] = tftypes.NewValue(v.Type(), nil)
		}
	}
	return tftypes.NewValue(planned.Type(), is), nil
}

// google makes a change at an API of Google. final is the state after it, and the
// other two are why it wasn't made.
func (s *Server) google(ctx context.Context, rt *ResourceType, c *change, w *write, prior, planned tftypes.Value) (final tftypes.Value, a answer, refused *tfprotov6.ApplyResourceChangeResponse, err error) {
	left := false // a request of this change
	refuse := func(detail string) (tftypes.Value, answer, *tfprotov6.ApplyResourceChangeResponse, error) {
		if left {
			return final, a, unmarked("update resource", detail), nil
		}
		refused, err := unsent.Refuse("update resource", detail)
		return final, a, refused, err
	}
	params, err := rt.whereIs(prior)
	if err != nil {
		return refuse(err.Error())
	}
	path, err := rt.address(rt.ReadPath, w.op, params)
	if err != nil {
		return refuse(err.Error())
	}
	client, err := rt.change(ctx)
	if err != nil {
		return refuse(err.Error())
	}

	// The state keeps what the user wrote and the API doesn't show, also what isn't
	// sent.
	had, err := names.AfterWrite(prior, planned)
	if err != nil {
		return refuse(err.Error())
	}

	// One request for everything, or one for each part.
	parts := []*discoverydoc.Part{nil}
	if each := w.how().Each; len(each) > 0 {
		parts = nil
		for i := range each {
			if c.touches(each[i]) {
				parts = append(parts, &each[i])
			}
		}
	}
	for i, part := range parts {
		so := func(text string) string { return text + progress(parts, i) }
		now, raw, err := rt.now(ctx, c, prior, params)
		if err != nil {
			return refuse(so("the read before the change failed. " + nothingYet(i) + err.Error()))
		}
		if differs := c.meanwhile(now, part); len(differs) > 0 {
			return refuse(so(fmt.Sprintf("%s of %s isn't what ubx knows any more. Somebody else changed it. %sPlan again to see what is there now.", strings.Join(differs, ", "), rt.TypeName, nothingYet(i))))
		}
		body, query, header := c.toGoogle(w, part, now, raw)
		if body, err = rt.around(w.op, body, params); err != nil {
			return refuse(so(nothingYet(i) + err.Error()))
		}
		besides(w.how(), body, query, c)
		to, _ := sameRequest(w.op, with(path, query))
		doCtx, cancel := withOperationTimeout(ctx, rt.Timeouts.Update)
		left = true
		status, answered, head, err := client.Send(doCtx, rt.call(w.op, restexec.Call{Method: w.method, Path: to, Type: w.media, Header: header, Body: body}))
		cancel()
		if err != nil {
			if _, ambiguous := classifyRESTError("update resource", err); ambiguous != nil {
				return final, a, nil, fmt.Errorf("%w%s", ambiguous, progress(parts, i))
			}
			return refuse(so(outdated(err)))
		}
		a = answer{w.op, status, answered, head, params}
		var diags []*tfprotov6.Diagnostic
		if final, diags, err = s.after(ctx, rt, a, "update", planned, had); err != nil {
			return final, a, nil, fmt.Errorf("%w%s", err, progress(parts, i))
		}
		if diags != nil {
			diags[0].Detail = so(diags[0].Detail)
			return final, a, &tfprotov6.ApplyResourceChangeResponse{Diagnostics: diags}, nil
		}
	}
	return final, a, nil, nil
}

func nothingYet(before int) string {
	if before > 0 {
		return ""
	}
	return "Nothing was sent. "
}

// progress says of a change that takes more requests than one which of them were
// done when one of them wasn't.
func progress(parts []*discoverydoc.Part, failed int) string {
	if len(parts) < 2 {
		return ""
	}
	of := func(parts []*discoverydoc.Part) string {
		var out []string
		for _, p := range parts {
			out = append(out, strings.Join(attrs(p.Of), "."))
		}
		return strings.Join(out, ", ")
	}
	text := "\nThe API takes one change in a request. "
	if failed > 0 {
		text += "Done: " + of(parts[:failed]) + ". "
	}
	text += "Failed: " + of(parts[failed:failed+1]) + "."
	if failed+1 < len(parts) {
		text += " Not sent: " + of(parts[failed+1:]) + "."
	}
	return text
}

// now reads the thing, and has it with the names of the attributes and as the API
// sent it.
func (rt *ResourceType) now(ctx context.Context, c *change, prior tftypes.Value, params map[string]string) (map[string]any, map[string]any, error) {
	path, err := rt.address(rt.ReadPath, rt.ReadOperation, params)
	if err != nil {
		return nil, nil, err
	}
	_, body, _, err := rt.ask(ctx, rt.ReadOperation, restexec.Call{Method: "GET", Path: path})
	if err != nil {
		return nil, nil, err
	}
	raw, ok := rt.thingIn(rt.ReadOperation, body).(map[string]any)
	if !ok {
		return nil, nil, errors.New("the answer has nothing in it")
	}
	v, err := valueFromResponse(raw, rt, c.was)
	if err == nil {
		v, err = applyNormalizers(v, rt.Drift.Normalize)
	}
	if err == nil {
		v, err = mergeCarryForward(v, prior, carryForwardFields(rt))
	}
	if err == nil {
		v, err = rt.keepOwn(v, prior)
	}
	if err != nil {
		return nil, nil, err
	}
	now, err := names.Object(v)
	if err != nil {
		return nil, nil, err
	}
	return names.Settable(now, rt.Names).(map[string]any), raw, nil
}

// meanwhile is what the change touches and isn't as the engine has it. The rest of
// a thing can be another one: a node that was added is no reason to keep a label
// from being changed.
func (c *change) meanwhile(now map[string]any, part *discoverydoc.Part) []string {
	var out []string
	for _, p := range slices.Concat(c.out, c.other) {
		n := at(c.rt.Names, p)
		if n == nil || part != nil && !overlap(p, attrs(part.Of)) {
			continue
		}
		if !same(valueAt(c.was, p), valueAt(now, p), n.Children) {
			out = append(out, strings.Join(p, "."))
		}
	}
	return out
}

func overlap(a, b []string) bool {
	n := min(len(a), len(b))
	return slices.Equal(a[:n], b[:n])
}

// toGoogle is what one request says: the body, the query, and the header.
func (c *change) toGoogle(w *write, part *discoverydoc.Part, now, raw map[string]any) (map[string]any, url.Values, map[string]string) {
	how, query, header := w.how(), url.Values{}, map[string]string(nil)
	// The rest of the thing is as it is now, and not as the engine has it.
	then := &change{rt: c.rt, was: now, is: clone(now).(map[string]any), out: c.out, other: c.other}
	for _, p := range slices.Concat(c.out, c.other) {
		lay(then.is, p, valueAt(c.is, p))
	}
	var body map[string]any
	switch {
	case part != nil:
		body = then.one(how, *part, raw)
	case how.Mask != "":
		var paths []string
		body, paths = then.masked(w)
		query.Set(how.Mask, strings.Join(paths, ","))
	case how.Replaces:
		body = then.replaced(w, raw)
	default:
		body = w.settable(then.merge(w, then.was, then.is, w.takes, c.rt.Names))
	}
	if part == nil {
		tag(body, raw, how.Tags)
	}
	for name, has := range how.Same {
		if v := raw[has]; v != nil {
			query.Set(name, fmt.Sprint(v))
		}
	}
	for name, v := range how.Says {
		query.Set(name, v)
	}
	if v := text(raw, "etag"); how.Match && v != "" {
		header = map[string]string{"If-Match": v}
	}
	return body, query, header
}

// masked is a body with nothing in it but what changes, and the paths of that. A
// path names a property of an object, and never something in a list or in a map: "a
// repeated field is not allowed except at the last position of a paths string"
// (google/protobuf/field_mask.proto). What is taken out is in the paths alone.
func (c *change) masked(w *write) (map[string]any, []string) {
	how := w.how()
	body, paths := map[string]any{}, map[string]bool{}
	for _, p := range slices.Concat(c.out, c.other) {
		in, all := w.takes, c.rt.Names
		var short, real []string
		for _, attr := range p {
			n := in[attr]
			if n == nil || in[""] != nil {
				break // the key of a map
			}
			short, real = append(short, attr), append(real, n.Real)
			in, all = n.Children, all[attr].Children
			if slices.Contains(how.Whole, strings.Join(real, ".")) {
				break
			}
		}
		if v := valueAt(c.is, short); v != nil {
			lay(body, real, names.ToAPI(names.Settable(v, in), in))
		}
		if how.Under != "" {
			real = real[1:]
		}
		paths[strings.Join(real, ".")] = true
	}
	return w.settable(body), slices.Sorted(maps.Keys(paths))
}

// replaced is all that a read has shown, with the change in it. What the schema
// doesn't know is in it too: it would be gone otherwise.
func (c *change) replaced(w *write, raw map[string]any) map[string]any {
	body := w.settable(clone(raw).(map[string]any))
	withoutOwn(body, w.takes)
	if own := discoverydoc.OwnOf(w.op); own.In == "" && w.takes != nil {
		known := map[string]bool{}
		for _, n := range w.takes {
			known[n.Real] = true
		}
		shown := propertiesOf(c.rt.shown)
		maps.DeleteFunc(body, func(name string, _ any) bool { return !known[name] && shown[name] != nil }) // the request has another schema
	}
	for _, p := range slices.Concat(c.out, c.other, c.hidden(w.takes, c.is, nil)) {
		in := w.takes
		var real []string
		for _, attr := range p {
			n := in.For(map[string]any{attr: nil})[attr]
			if n == nil {
				break
			}
			real, in = append(real, n.Real), n.Children
		}
		if len(real) < len(p) {
			continue
		}
		v := valueAt(c.is, p)
		if v != nil {
			v = names.ToAPI(names.Settable(v, in), in)
		}
		lay(body, real, v)
	}
	retag(body, raw, resourcemap.RequestBodySchema(w.op))
	return body
}

// withoutOwn takes out what only the server sets and the document doesn't mark.
func withoutOwn(v any, in names.Tree) {
	switch v := v.(type) {
	case []any:
		for _, one := range v {
			withoutOwn(one, in)
		}
	case map[string]any:
		for _, n := range in.For(v) {
			if n.ReadOnly {
				delete(v, n.Real)
			} else {
				withoutOwn(v[n.Real], n.Children)
			}
		}
	}
}

// retag puts the tags back that a body lost as something that only the API sets. The
// network interfaces of an instance have one each.
func retag(body, raw any, s *openapi3.Schema) {
	switch body := body.(type) {
	case []any:
		if list, ok := raw.([]any); ok && len(list) == len(body) && s.Items != nil {
			for i := range body {
				retag(body[i], list[i], s.Items.Value)
			}
		}
	case map[string]any:
		from, _ := raw.(map[string]any)
		for name, p := range propertiesOf(s) {
			if from[name] == nil {
				continue
			}
			if discoverydoc.Tagged(p.Value) {
				body[name] = from[name]
			} else if body[name] != nil {
				retag(body[name], from[name], p.Value)
			}
		}
	}
}

// hidden are the paths of what has a value and isn't shown by the API. In a list
// it is the list, as the state has it.
func (c *change) hidden(in names.Tree, v map[string]any, at []string) [][]string {
	var out [][]string
	for attr, n := range in.For(v) {
		all := c.rt.Names
		for _, a := range at {
			if one := all.For(map[string]any{a: nil})[a]; one != nil {
				all = one.Children
			}
		}
		one, here := all.For(v)[attr], append(slices.Clone(at), attr)
		if v[attr] == nil || one == nil || n.ReadOnly {
			continue
		}
		if m, ok := v[attr].(map[string]any); one.WriteOnly || !ok && one.Children.Hides() {
			out = append(out, here)
		} else if ok {
			out = append(out, c.hidden(n.Children, m, here)...)
		}
	}
	return out
}

// one is a request that changes one part, with what every request has to have.
func (c *change) one(how *discoverydoc.Change, part discoverydoc.Part, raw map[string]any) map[string]any {
	body := map[string]any{}
	for _, p := range how.Each {
		path := attrs(p.Of)
		if p.As != part.As && !p.Always {
			continue
		}
		from := c.is
		if p.As != part.As {
			from = c.was // another request changes it
		}
		v := valueAt(from, path)
		if v != nil {
			in := at(c.rt.Names, path).Children
			v = names.ToAPI(names.Settable(v, in), in)
		} else if p.As != part.As {
			v = valueAt(raw, p.Of) // only the API sets it, as the version of a cluster
		}
		if v != nil && p.Text {
			v = fmt.Sprint(v)
		}
		if p.Wrap != "" {
			around := map[string]any{}
			if v != nil {
				around[p.Wrap] = v
			}
			v = around
		}
		if v != nil {
			body[p.As] = v
		}
	}
	if v := text(raw, "etag"); v != "" {
		body["etag"] = v
	}
	return body
}

// tag puts into a body what says which state of the thing it is about, as the read
// has it. The API refuses the change if that isn't the last one.
//
// An object that isn't in the change needs none, and the one for the labels is only
// for them.
func tag(body, raw map[string]any, tags [][]string) {
	for _, path := range tags {
		last := len(path) - 1
		in, ok := valueAt(body, path[:last]).(map[string]any)
		if v := text(raw, path...); ok && v != "" && (path[last] != "labelFingerprint" || has(in, "labels")) {
			in[path[last]] = v
		}
	}
}

func has(m map[string]any, name string) bool { _, ok := m[name]; return ok }

// besides puts what belongs next to the thing into a body that is around it.
func besides(how *discoverydoc.Change, body map[string]any, query url.Values, c *change) {
	if how.InBody {
		body[how.Mask] = query.Get(how.Mask)
		query.Del(how.Mask)
	}
	for _, name := range how.With {
		if v := c.is[uschema.ToSnakeCase(name)]; v != nil {
			body[name] = v
		}
	}
}

func with(path string, query url.Values) string {
	if len(query) == 0 {
		return path
	}
	if strings.Contains(path, "?") {
		return path + "&" + query.Encode()
	}
	return path + "?" + query.Encode()
}

// outdated is the text of an API that refused a change, with what it means if
// that is because the thing isn't what the read has shown any more.
//
// Compute answers with 412 conditionNotMet, others with 409 and the status
// ABORTED: "Aborted: concurrency control conflict, such as a read-modify-write
// conflict" (google/rpc/code.proto). Some say FAILED_PRECONDITION with a 400, and
// name the etag.
func outdated(err error) string {
	if changedSince(err) {
		return "It was changed after ubx had read it, so nothing was done. Plan again to see what is there now. " + err.Error()
	}
	return err.Error()
}

func changedSince(err error) bool {
	var refused *restexec.APIError
	if !errors.As(err, &refused) {
		return false
	}
	text := strings.ToLower(refused.Text())
	names := strings.Contains(text, "etag") || strings.Contains(text, "fingerprint")
	aborted := strings.Contains(text, "aborted")
	code := refused.StatusCode
	return code == http.StatusPreconditionFailed || code == http.StatusConflict && (names || aborted) || code == http.StatusBadRequest && names
}

// apart says which method of the API is the one for a change that the ordinary one
// doesn't take, or "".
func (rt *ResourceType) apart(paths [][]string) string {
	own := discoverydoc.OwnOf(rt.ReadOperation).Apart
	var with []string
	for _, p := range paths {
		if len(p) > 0 && own[p[0]] != "" {
			with = append(with, fmt.Sprintf("%s with a method of its own, %s", strings.Join(p, "."), own[p[0]]))
		}
	}
	if len(with) == 0 {
		return ""
	}
	return fmt.Sprintf("The API changes %s. This version of the provider can't send that. Nothing was sent. "+
		"To replace the %s instead, destroy it and create it again, which loses what is in it.", strings.Join(with, ", and "), rt.TypeName)
}

// lay puts a value at a path, and takes away what is there if it is nil.
func lay(in map[string]any, path []string, v any) {
	for _, name := range path[:len(path)-1] {
		next, ok := in[name].(map[string]any)
		if !ok {
			if v == nil {
				return
			}
			next = map[string]any{}
			in[name] = next
		}
		in = next
	}
	if last := path[len(path)-1]; v == nil {
		delete(in, last)
	} else {
		in[last] = v
	}
}

func clone(v any) any {
	switch v := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, e := range v {
			out[k] = clone(e)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, e := range v {
			out[i] = clone(e)
		}
		return out
	}
	return v
}
