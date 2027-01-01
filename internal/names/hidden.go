package names

import (
	"fmt"
	"maps"
	"slices"

	"github.com/hashicorp/terraform-plugin-go/tftypes"

	uschema "github.com/ubiquex/ubx-provider-dynamic/internal/schema"
)

// An API takes some properties and never shows them again: a password, or where the code of a function was copied from. Without a value
// in the state each plan would ask for them again, and a change of one that is
// fixed at creation is refused. So the state keeps what was sent.
//
// That is what was sent and not what is there. If somebody changes a password
// elsewhere, nothing here can see it.

// KeepHidden is what the API shows, with what it never shows as had has it. Both
// have the names of the attributes.
func KeepHidden(shown, had any, names Tree) any {
	if had == nil || !names.Hides() {
		return shown
	}
	if shown == nil {
		// AWS leaves out an object that has nothing else in it. If something
		// was sent that it would show, then the object is gone.
		if OnlyHidden(had, names) {
			return had
		}
		return nil
	}
	switch shown := shown.(type) {
	case map[string]any:
		had, _ := had.(map[string]any)
		out := maps.Clone(shown)
		for attr, n := range names.For(had, shown) {
			if n.WriteOnly && (out[attr] == nil || had[attr] != nil && (same(had, shown, attr, names) || another(had[attr], out[attr]))) {
				out[attr] = had[attr]
			} else if v := KeepHidden(out[attr], had[attr], n.Children); v != nil {
				out[attr] = v
			}
		}
		return out
	case []any:
		had, _ := had.([]any)
		out := make([]any, len(shown))
		from := pairs(shown, had, names)
		for i, e := range shown {
			if out[i] = e; from[i] >= 0 {
				out[i] = KeepHidden(e, had[from[i]], names)
			}
		}
		return out
	}
	return shown
}

// same says whether what a request takes still is what was sent, if the API shows
// an object instead that has it. A request can have another word for it: until
// the object changes, what was sent counts.
func same(had, shown map[string]any, attr string, names Tree) bool {
	as := uschema.ShownAs(attr)
	if n := names[as]; n == nil || len(n.Keys) == 0 {
		return false
	}
	was := names[as].key(had[as])
	return was == nil || Same(was, names[as].key(shown[as]))
}

// another says whether the answer has something else under the name of an object
// that was sent. A create at Cloudflare takes how long a token is good for as
// token, and answers with the token.
func another(had, shown any) bool {
	_, sent := had.(map[string]any)
	_, text := shown.(string)
	return sent && text
}

// pairs says for each element of shown which one of had it is, or -1. An API can
// give a list back in another order, so an element is the first one that has
// the same in it, as far as the API shows it. What is left over is taken in order,
// if there is no more and no less of it.
func pairs(shown, had []any, names Tree) []int {
	out, taken := make([]int, len(shown)), make([]bool, len(had))
	for i := range shown {
		out[i] = -1
		if i < len(had) && fits(had[i], shown[i], names) {
			out[i], taken[i] = i, true
		}
	}
	for i := range shown {
		for j := range had {
			if out[i] < 0 && !taken[j] && fits(had[j], shown[i], names) {
				out[i], taken[j] = j, true
			}
		}
	}
	if len(shown) == len(had) {
		j := 0
		for i := range shown {
			if out[i] < 0 {
				for taken[j] {
					j++
				}
				out[i], taken[j] = j, true
			}
		}
	}
	return out
}

// fits says whether shown has everything of had that the API shows.
func fits(had, shown any, names Tree) bool {
	switch had := had.(type) {
	case map[string]any:
		if len(names) == 0 {
			break
		}
		shown, _ := shown.(map[string]any)
		for attr, n := range names.For(had) {
			if had[attr] == nil || n.ReadOnly || n.WriteOnly {
				continue
			}
			if shown[attr] == nil && OnlyHidden(had[attr], n.Children) {
				continue
			}
			if !fits(had[attr], shown[attr], n.Children) {
				return false
			}
		}
		return true
	case []any:
		shown, _ := shown.([]any)
		if len(shown) != len(had) {
			return false
		}
		for i := range had {
			if !fits(had[i], shown[i], names) {
				return false
			}
		}
		return true
	}
	return Same(had, shown)
}

// OnlyHidden says whether v is an object or a list with nothing in it that the
// API shows. The code of a function that is only a place in S3 is one, and so is an
// object that nobody wrote anything into.
func OnlyHidden(v any, names Tree) bool {
	switch v := v.(type) {
	case map[string]any:
		if len(names) == 0 {
			return len(v) == 0
		}
		for attr, n := range names.For(v) {
			if v[attr] != nil && !n.ReadOnly && !n.WriteOnly && !OnlyHidden(v[attr], n.Children) {
				return false
			}
		}
		return true
	case []any:
		return !slices.ContainsFunc(v, func(e any) bool { return !OnlyHidden(e, names) })
	}
	return false
}

// HiddenAndUnset says whether the API never shows what is at the path, and v has no
// value there.
func HiddenAndUnset(v any, path []string, names Tree) bool {
	hidden := false
	for _, attr := range path {
		in, _ := v.(map[string]any)
		n := names.For(in)[attr]
		if n == nil {
			return false
		}
		hidden, v, names = hidden || n.WriteOnly, in[attr], n.Children
	}
	return hidden && v == nil
}

// AfterWrite is what a resource has after a create or a change: what was
// planned, and for what the plan doesn't say what it had.
func AfterWrite(prior, planned tftypes.Value) (map[string]any, error) {
	out, err := Object(planned)
	if err != nil || prior.IsNull() {
		return out, err
	}
	was, err := Object(prior)
	if err != nil {
		return nil, fmt.Errorf("encode prior state: %w", err)
	}
	maps.Copy(was, out)
	return was, nil
}

// Patchable are the names without what is fixed at creation and never shown.
// For AWS such a value is a new one in every patch that has it, the same value
// included ("createOnlyProperties [...] cannot be updated"). hidden and fixed
// say so of what the names are in.
func Patchable(names Tree, hidden, fixed bool) Tree {
	if !hidden && !names.Hides() {
		return names
	}
	out := Tree{}
	for attr, n := range names {
		hidden, fixed := hidden || n.WriteOnly, fixed || n.CreateOnly
		if hidden && fixed {
			continue
		}
		one := *n
		one.Children = Patchable(n.Children, hidden, fixed)
		out[attr] = &one
	}
	return out
}

// Unsendable are the paths of what is fixed at creation and never shown, in an
// object that can't be without it. names are those of what v is, with hidden and
// fixed as in Patchable. A change of anything around it can't be sent: the API
// refuses the object without it, and refuses a patch that has it.
func Unsendable(v any, names Tree, hidden, fixed bool, at ...string) (out [][]string) {
	switch v := v.(type) {
	case []any:
		for _, e := range v {
			if in := Unsendable(e, names, hidden, fixed, at...); len(in) > 0 {
				return in // one element says it for all
			}
		}
	case map[string]any:
		names = names.For(v)
		for _, attr := range slices.Sorted(maps.Keys(names)) {
			n, here := names[attr], append(slices.Clone(at), attr)
			if v[attr] == nil || n.ReadOnly {
				continue
			}
			if hidden, fixed := hidden || n.WriteOnly, fixed || n.CreateOnly; !hidden || !fixed {
				out = append(out, Unsendable(v[attr], n.Children, hidden, fixed, here...)...)
			} else if n.Required {
				out = append(out, here)
			}
		}
	}
	return out
}
