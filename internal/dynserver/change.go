package dynserver

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/ubiquex/ubx-provider-dynamic/internal/names"
)

// change is an update on its way: what there is, what is planned, and what is
// different, each by the names of the attributes.
type change struct {
	rt      *ResourceType
	was, is map[string]any
	// had is what there is with what only the API sets.
	had map[string]any
	// out are the paths of what is taken out, and other of what gets another
	// value.
	out, other [][]string
}

// difference compares the two states of an update. What isn't known in the
// planned one stays as it was, and what only the API sets is no part of it.
func (rt *ResourceType) difference(prior, planned tftypes.Value) (*change, error) {
	was, err := names.Object(prior)
	if err != nil {
		return nil, fmt.Errorf("encode prior state: %w", err)
	}
	is, err := names.AfterWrite(prior, planned)
	if err != nil {
		return nil, fmt.Errorf("encode planned state: %w", err)
	}
	rt.withoutApplied(was)
	c := &change{rt: rt, had: was, was: names.Settable(was, rt.Names).(map[string]any), is: names.Settable(is, rt.Names).(map[string]any)}
	c.compare(c.was, c.is, rt.Names, nil)
	return c, nil
}

func (c *change) compare(was, is map[string]any, all names.Tree, at []string) {
	all = all.For(was, is)
	for _, attr := range slices.Sorted(maps.Keys(all)) {
		n, a, b, here := all[attr], was[attr], is[attr], append(slices.Clone(at), attr)
		x, bothMaps := a.(map[string]any)
		y, isMap := b.(map[string]any)
		switch {
		case n.ReadOnly || same(a, b, n.Children):
		case b == nil:
			c.out = append(c.out, here)
		case bothMaps && isMap && len(n.Children) > 0:
			c.compare(x, y, n.Children, here)
		case bothMaps && isMap && slices.ContainsFunc(slices.Collect(maps.Keys(x)), func(k string) bool { return y[k] == nil }):
			c.out = append(c.out, here) // a key of a map, which is part of the value
		default:
			c.other = append(c.other, here)
		}
	}
}

func same(a, b any, in names.Tree) bool {
	return names.Same(names.ToAPI(a, in), names.ToAPI(b, in))
}

// request chooses the operation that can say the whole change. If none can,
// cannot has what is in the way.
//
// A PATCH has only the change in it and leaves the rest alone, so it is the
// first choice. Not in Azure if something is taken out: a PUT without it is
// what a template sends, and the way that every service there has to know. A
// null in a PATCH is one that a service answers with 400 "if the field cannot
// be deleted", and most of what a program doesn't have was set by the service:
// https://github.com/microsoft/api-guidelines/blob/vNext/azure/Guidelines.md
func (c *change) request() (w *write, body map[string]any, cannot []string) {
	ways := slices.Clone(c.rt.Updates)
	if len(c.out) > 0 {
		slices.SortStableFunc(ways, func(a, b *write) int { return b.standing() - a.standing() })
	}
	for _, w := range ways {
		var body map[string]any
		var not []string
		if w.how() != nil {
			not = c.says(w)
		} else if w.method == "PUT" {
			body, not = c.whole(w)
		} else {
			body, not = c.part(w)
		}
		if len(not) == 0 && w.how() != nil {
			return w, nil, nil
		}
		if len(not) == 0 {
			finish(body, w.takes, c.was, c.is)
			c.keepApplied(body)
			return w, body, nil
		}
		if cannot == nil || len(not) < len(cannot) {
			cannot = not
		}
	}
	return nil, nil, cannot
}

// finish puts into the body of a change what the operation requires and nobody
// could have written. Datadog has another data.type for the change of a RUM
// application than for its create, and each is the only one that is taken. And
// Azure wants the properties of a query pack in every PUT, with nothing in them,
// because all of them are its own.
func finish(body map[string]any, takes names.Tree, was, is map[string]any) {
	for attr, n := range takes {
		a, b := asObject(was[attr]), asObject(is[attr])
		v := body[n.Real]
		in, isObject := v.(map[string]any)
		switch {
		case isObject:
			finish(in, n.Children, a, b)
		case v == nil && n.Required && !n.ReadOnly && n.Told && !takesAny(n.Children):
			body[n.Real] = map[string]any{}
		case v != nil && n.Only != "" && names.Same(was[attr], is[attr]) && !strings.EqualFold(fmt.Sprint(v), n.Only):
			body[n.Real] = n.Only
		}
	}
}

// takesAny is that there is something in an object that a user can set. Then an
// empty one says something too.
func takesAny(all names.Tree) bool {
	for _, n := range all {
		if !n.ReadOnly {
			return true
		}
	}
	return false
}

func asObject(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

// standing is how much an operation is the one for taking something out.
func (w *write) standing() int {
	if w.method == "PUT" && w.azure {
		return 1
	}
	return 0
}

// whole is the body of a PUT: all that is planned. What is taken out isn't in
// it. For what the API never shows that isn't enough. An API keeps a password
// that a PUT doesn't mention, and nobody would see it.
func (c *change) whole(w *write) (map[string]any, []string) {
	cannot := c.beyond(w)
	for _, p := range c.out {
		if n := at(c.rt.Names, p); n != nil && (n.WriteOnly || n.Children.Hides() && names.OnlyHidden(valueAt(c.was, p), n.Children)) {
			cannot = append(cannot, strings.Join(p, "."))
		}
	}
	// What is in the path is in the body too if it changes, or has to be there.
	same := slices.DeleteFunc(c.rt.inPath(), func(attr string) bool { return c.rt.isOwn(attr) || !names.Same(c.was[attr], c.is[attr]) })
	body := w.put(c.is, same)
	tagged(body, w.takes, c.had)
	return body, cannot
}

// tagged puts the ETag into a body that has a place for it. ubx reads a thing
// right before a change, so had is the one of that read. It isn't the one of the
// plan, which an undo takes from before.
func tagged(body map[string]any, takes names.Tree, had map[string]any) {
	for attr, n := range takes {
		if in, ok := body[n.Real].(map[string]any); ok {
			tagged(in, n.Children, asObject(had[attr]))
		} else if tag, _ := had[attr].(string); n.Tag && tag != "" {
			body[n.Real] = tag
		}
	}
}

// beyond are the changes that the body of an operation has no place for.
func (c *change) beyond(w *write) []string {
	var out []string
	for _, p := range append(slices.Clone(c.out), c.other...) {
		// A property that a request requires can't be missing in it.
		n, gone := at(w.takes, p), valueAt(c.is, p) == nil
		if n == nil || n.ReadOnly || gone && n.Required || n.Only != "" && !gone && valueAt(c.is, p) != n.Only {
			out = append(out, strings.Join(p, "."))
		} else if all := at(c.rt.Names, p); !gone {
			out = append(out, misses(valueAt(c.is, p), n.Children, all.Children, strings.Join(p, "."))...)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// part is the body of a PATCH.
func (c *change) part(w *write) (map[string]any, []string) {
	cannot := c.beyond(w)
	if w.merges {
		return w.settable(c.merge(w, c.was, c.is, w.takes, c.rt.Names)), cannot
	}
	// Outside a merge patch only the schema can say that a null is taken. What
	// is in an object goes as a whole, because an API can replace it.
	out := map[string]any{}
	for attr, n := range w.takes {
		all := c.rt.Names[attr]
		changed := all != nil && !all.ReadOnly && !same(c.was[attr], c.is[attr], all.Children)
		switch {
		case n.ReadOnly || !changed && !n.Required:
		case c.is[attr] != nil:
			out[n.Real] = names.ToAPI(names.Settable(c.is[attr], n.Children), n.Children)
		case changed && n.Nullable:
			out[n.Real] = nil
		case changed:
			cannot = append(cannot, attr)
		}
	}
	return w.settable(out), cannot
}

// merge is a JSON merge patch (RFC 7386): what changed, with a null for what is
// taken out, and a list as a whole.
func (c *change) merge(w *write, was, is map[string]any, takes, all names.Tree) map[string]any {
	out := map[string]any{}
	takes, all = takes.For(was, is), all.For(was, is)
	for attr, n := range takes {
		one := all[attr]
		if one == nil || one.ReadOnly || n.ReadOnly {
			continue
		}
		a, b := was[attr], is[attr]
		x, bothMaps := a.(map[string]any)
		y, isMap := b.(map[string]any)
		switch changed := !same(a, b, one.Children); {
		case !changed && (!n.Required || w.partial || b == nil):
		case b == nil:
			out[n.Real] = nil
		case changed && w.how() != nil && !w.how().Nulls:
			// What is in the body can take the place of all that was there, so an object
			// is in it as a whole.
			out[n.Real] = names.ToAPI(names.Settable(b, n.Children), n.Children)
		case changed && w.how() != nil && n.Children[""] != nil: // an API can have the entries of a map as a whole
			whole, _ := names.ToAPI(names.Settable(b, n.Children), n.Children).(map[string]any)
			for k := range x {
				if y[k] == nil {
					whole[k] = nil
				}
			}
			out[n.Real] = whole
		case changed && bothMaps && isMap && len(n.Children) > 0:
			out[n.Real] = c.merge(w, x, y, n.Children, one.Children)
		case changed && bothMaps && isMap:
			out[n.Real] = mergeOpen(x, y)
		default:
			out[n.Real] = names.ToAPI(names.Settable(b, n.Children), n.Children)
		}
	}
	return out
}

// mergeOpen is a merge patch for a value with the user's own keys, like tags.
// All of them are in it and not only the ones that changed: there are services
// that take the tags in a PATCH for all of them.
func mergeOpen(was, is map[string]any) map[string]any {
	out := maps.Clone(is)
	for k, a := range was {
		x, bothMaps := a.(map[string]any)
		y, isMap := is[k].(map[string]any)
		if is[k] == nil {
			out[k] = nil
		} else if bothMaps && isMap {
			out[k] = mergeOpen(x, y)
		}
	}
	return out
}

// kept are the paths of what the change was to take out and the API still
// shows as it was, if the change was nothing else. Then nothing happened.
//
// If something else changed too, the state says what is still there. ubx counts
// each value inside an object that the program doesn't have as one to take out,
// and a default of the API is one of them in every change.
func (c *change) kept(now map[string]any) []string {
	if len(c.other) > 0 {
		return nil
	}
	var out []string
	for _, p := range c.out {
		n := at(c.rt.Names, p)
		if n == nil || n.WriteOnly || !same(valueAt(c.was, p), valueAt(now, p), n.Children) {
			return nil
		}
		out = append(out, strings.Join(p, "."))
	}
	return out
}

// fill completes the two states with what one of them knows of the path.
//
// What isn't known in the plan is what it was. And after an import nothing
// knows the parameters that are only in the path of the create, like the
// organization of a repository. The value that the user writes for one is no
// change.
func (rt *ResourceType) fill(prior, planned tftypes.Value) (tftypes.Value, tftypes.Value, error) {
	prior, err := rt.placed(prior)
	if err != nil {
		return prior, planned, err
	}
	var was, is map[string]tftypes.Value
	if err := prior.As(&was); err != nil {
		return prior, planned, fmt.Errorf("decode prior state: %w", err)
	}
	if err := planned.As(&is); err != nil {
		return prior, planned, fmt.Errorf("decode planned state: %w", err)
	}
	was, is = maps.Clone(was), maps.Clone(is)
	rt.keepStands(was, is)
	inRead := rt.inPath()
	for _, attr := range rt.onlyPath() {
		if !is[attr].IsKnown() {
			is[attr] = was[attr]
		} else if was[attr].IsNull() && !slices.Contains(inRead, attr) {
			was[attr] = is[attr]
		}
	}
	return tftypes.NewValue(prior.Type(), was), tftypes.NewValue(planned.Type(), is), nil
}

// fixed is the answer to a change of something that is fixed at creation.
func (rt *ResourceType) fixed(paths [][]string, prior, planned tftypes.Value) string {
	text := names.WhyFixed("The API", rt.TypeName, paths, prior, rt.Names)
	if len(rt.Updates) == 0 {
		text = "There is no update operation. " + text
	}
	is, err := names.AfterWrite(prior, planned)
	if err != nil {
		return text
	}
	var gone []string
	for _, p := range paths {
		if valueAt(is, p) == nil {
			gone = append(gone, strings.Join(p, "."))
		}
	}
	if len(gone) > 0 {
		text += fmt.Sprintf(" The program has no value for %s. If the API set it by itself, write the value that it has.", strings.Join(gone, ", "))
	}
	return text
}

// cannot is the answer to a change that no operation can say.
func (rt *ResourceType) cannot(paths []string) string {
	if len(rt.Updates) == 0 {
		return fmt.Sprintf("the operation to change %s takes nothing. Nothing was sent.", rt.TypeName)
	}
	return fmt.Sprintf("no request to change %s has a way to say what becomes of %s. Nothing was sent.", rt.TypeName, strings.Join(paths, ", "))
}

// at is the name at a path, and valueAt the value there.
func at(in names.Tree, path []string) *names.Name {
	var n *names.Name
	for _, attr := range path {
		if n = in.For(map[string]any{attr: nil})[attr]; n == nil {
			return nil
		}
		in = n.Children
	}
	return n
}

func valueAt(v any, path []string) any {
	for _, attr := range path {
		m, _ := v.(map[string]any)
		v = m[attr]
	}
	return v
}
