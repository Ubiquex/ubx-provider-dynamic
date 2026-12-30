package server

import (
	"fmt"
	"maps"
	"slices"

	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/ubiquex/ubx-provider-dynamic/internal/cloudformation"
)

// AWS takes some properties and never shows them again (writeOnlyProperties):
// a password, or where the code of a function was copied from. Without a value
// in the state each plan would ask for them again, and a change of one that is
// fixed at creation is refused. So the state keeps what was sent.
//
// That is what was sent and not what is there. If somebody changes a password
// elsewhere, nothing here can see it.

// keepHidden is what AWS shows, with what it never shows as had has it. Both
// have the names of the attributes.
func keepHidden(shown, had any, names cloudformation.WireNames) any {
	if had == nil || !names.Hides() {
		return shown
	}
	if shown == nil {
		// AWS leaves out an object that has nothing else in it. If something
		// was sent that it would show, then the object is gone.
		if onlyHidden(had, names) {
			return had
		}
		return nil
	}
	switch shown := shown.(type) {
	case map[string]any:
		had, _ := had.(map[string]any)
		out := maps.Clone(shown)
		for attr, n := range names {
			if n.WriteOnly && out[attr] == nil {
				out[attr] = had[attr]
			} else if v := keepHidden(out[attr], had[attr], n.Children); v != nil {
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
				out[i] = keepHidden(e, had[from[i]], names)
			}
		}
		return out
	}
	return shown
}

// pairs says for each element of shown which one of had it is, or -1. AWS can
// give a list back in another order, so an element is the first one that has
// the same in it, as far as AWS shows it. What is left over is taken in order,
// if there is no more and no less of it.
func pairs(shown, had []any, names cloudformation.WireNames) []int {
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

// fits says whether shown has everything of had that AWS shows.
func fits(had, shown any, names cloudformation.WireNames) bool {
	switch had := had.(type) {
	case map[string]any:
		if len(names) == 0 {
			break
		}
		shown, _ := shown.(map[string]any)
		for attr, n := range names {
			if had[attr] == nil || n.ReadOnly || n.WriteOnly {
				continue
			}
			if shown[attr] == nil && onlyHidden(had[attr], n.Children) {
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
	return sameJSON(had, shown)
}

// onlyHidden says whether v is an object or a list with nothing in it that AWS
// shows. The code of a function that is only a place in S3 is one, and so is an
// object that nobody wrote anything into.
func onlyHidden(v any, names cloudformation.WireNames) bool {
	switch v := v.(type) {
	case map[string]any:
		if len(names) == 0 {
			return len(v) == 0
		}
		for attr, n := range names {
			if v[attr] != nil && !n.ReadOnly && !n.WriteOnly && !onlyHidden(v[attr], n.Children) {
				return false
			}
		}
		return true
	case []any:
		return !slices.ContainsFunc(v, func(e any) bool { return !onlyHidden(e, names) })
	}
	return false
}

// hiddenAndUnset says whether AWS never shows what is at the path, and v has no
// value there.
func hiddenAndUnset(v any, path []string, names cloudformation.WireNames) bool {
	hidden := false
	for _, attr := range path {
		in, _ := v.(map[string]any)
		n := names[attr]
		hidden, v, names = hidden || n.WriteOnly, in[attr], n.Children
	}
	return hidden && v == nil
}

// hiddenTakenOut are the attributes that a change takes out and that AWS never
// shows any of. A patch can't say that: what AWS shows doesn't have them, so
// there is nothing to remove, and it takes only a new value.
func hiddenTakenOut(prior, planned tftypes.Value, rt *cloudformation.BuiltResource) ([]string, error) {
	was, err := objectAsMap(prior)
	if err != nil {
		return nil, fmt.Errorf("encode prior state: %w", err)
	}
	is, err := objectAsMap(planned)
	if err != nil {
		return nil, fmt.Errorf("encode planned state: %w", err)
	}
	var out []string
	for _, attr := range slices.Sorted(maps.Keys(is)) {
		n := rt.WireNames[attr]
		if is[attr] == nil && was[attr] != nil && n != nil && (n.WriteOnly || n.Children.Hides() && onlyHidden(was[attr], n.Children)) {
			out = append(out, attr)
		}
	}
	return out, nil
}

// afterWrite is what a resource has after a create or a change: what was
// planned, and for what the plan doesn't say what it had.
func afterWrite(prior, planned tftypes.Value) (map[string]any, error) {
	out, err := objectAsMap(planned)
	if err != nil || prior.IsNull() {
		return out, err
	}
	was, err := objectAsMap(prior)
	if err != nil {
		return nil, fmt.Errorf("encode prior state: %w", err)
	}
	maps.Copy(was, out)
	return was, nil
}

// patchable are the names without what is fixed at creation and never shown.
// For AWS such a value is a new one in every patch that has it, the same value
// included ("createOnlyProperties [...] cannot be updated"). hidden and fixed
// say so of what the names are in.
func patchable(names cloudformation.WireNames, hidden, fixed bool) cloudformation.WireNames {
	if !hidden && !names.Hides() {
		return names
	}
	out := cloudformation.WireNames{}
	for attr, n := range names {
		hidden, fixed := hidden || n.WriteOnly, fixed || n.CreateOnly
		if hidden && fixed {
			continue
		}
		one := *n
		one.Children = patchable(n.Children, hidden, fixed)
		out[attr] = &one
	}
	return out
}
