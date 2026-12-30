package server

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/ubiquex/ubx-provider-dynamic/internal/cloudformation"
	"github.com/ubiquex/ubx-provider-dynamic/internal/wire"
)

// fixedChanges are the properties that AWS takes only in a create and that
// planned has another value for, each by its path. A list that has such a
// property in its elements stands for them.
//
// An attribute that isn't fully known yet doesn't count. A plan can have one,
// and an apply has the value.
func fixedChanges(prior, planned tftypes.Value, rt *cloudformation.BuiltResource) ([][]string, error) {
	was, err := objectAsMap(prior)
	if err != nil {
		return nil, fmt.Errorf("encode prior state: %w", err)
	}
	var attrs map[string]tftypes.Value
	if err := planned.As(&attrs); err != nil {
		return nil, fmt.Errorf("decode planned state: %w", err)
	}
	is := maps.Clone(was)
	for name, v := range attrs {
		if !v.IsFullyKnown() {
			continue
		}
		if is[name], err = wire.ToJSON(v); err != nil {
			return nil, fmt.Errorf("encode planned state: field %q: %w", name, err)
		}
	}
	return fixedInside(was, is, rt.WireNames, nil), nil
}

func fixedInside(was, is any, names cloudformation.WireNames, at []string) [][]string {
	before, isList := was.([]any)
	after, isListToo := is.([]any)
	if isList || isListToo {
		// An element can come or go. If one goes and another comes, one was
		// changed in what is fixed.
		left := map[string]int{}
		for _, e := range before {
			left[fixedPart(e, names)]++
		}
		came := 0
		for _, e := range after {
			if part := fixedPart(e, names); left[part] > 0 {
				left[part]--
			} else {
				came++
			}
		}
		for _, n := range left {
			if n > 0 && came > 0 {
				return [][]string{at}
			}
		}
		return nil
	}
	x, _ := was.(map[string]any)
	y, _ := is.(map[string]any)
	var out [][]string
	for _, attr := range slices.Sorted(maps.Keys(names)) {
		n, here := names[attr], append(slices.Clone(at), attr)
		switch {
		case n.ReadOnly:
		case !n.CreateOnly:
			out = append(out, fixedInside(x[attr], y[attr], n.Children, here)...)
		case !sameJSON(rekeyToReal(x[attr], n.Children), rekeyToReal(y[attr], n.Children)):
			out = append(out, here)
		}
	}
	return out
}

// fixedPart is what is fixed at creation in a value, as text.
func fixedPart(v any, names cloudformation.WireNames) string {
	raw, _ := json.Marshal(onlyFixed(v, names))
	return string(raw)
}

func onlyFixed(v any, names cloudformation.WireNames) any {
	switch v := v.(type) {
	case []any:
		out, some := make([]any, len(v)), false
		for i, e := range v {
			out[i] = onlyFixed(e, names)
			some = some || out[i] != nil
		}
		if some {
			return out
		}
	case map[string]any:
		out := map[string]any{}
		for attr, n := range names {
			switch e := v[attr]; {
			case e == nil || n.ReadOnly:
			case n.CreateOnly:
				out[attr] = rekeyToReal(e, n.Children)
			default:
				if part := onlyFixed(e, n.Children); part != nil {
					out[attr] = part
				}
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	return nil
}

// refuseFixed is the answer to a change of something that is fixed at
// creation. AWS would refuse it, and without it the change would look done.
//
// The state has no value for one that AWS never shows if the resource wasn't
// created with it here. Then nobody can say whether this is a change at all.
func refuseFixed(rt *cloudformation.BuiltResource, paths [][]string, prior tftypes.Value) []*tfprotov6.Diagnostic {
	was, _ := objectAsMap(prior)
	var names, open []string
	for _, p := range paths {
		name := strings.Join(p, ".")
		names = append(names, name)
		if hiddenAndUnset(was, p, rt.WireNames) {
			open = append(open, name)
		}
	}
	text := fmt.Sprintf("AWS takes %s only in the create of %s. This change takes a destroy and a create. Nothing was sent.", strings.Join(names, ", "), rt.TypeName)
	if len(open) > 0 {
		text += fmt.Sprintf(" AWS never shows %s, and the state has no value for it. If the resource has this value already, leave it out here.", strings.Join(open, ", "))
	}
	return diagError("fixed at creation", text)
}

// nothingSent is the answer to a change that leaves nothing to send. It is
// only an error if the planned state is another one than the prior state.
func nothingSent(prior, planned tftypes.Value, rt *cloudformation.BuiltResource) ([]*tfprotov6.Diagnostic, error) {
	was, err := objectAsMap(prior)
	if err != nil {
		return nil, fmt.Errorf("encode prior state: %w", err)
	}
	is, err := objectAsMap(planned)
	if err != nil {
		return nil, fmt.Errorf("encode planned state: %w", err)
	}
	var owned, open []string
	for _, attr := range slices.Sorted(maps.Keys(rt.WireNames)) {
		v, known := is[attr]
		switch {
		case !known && was[attr] != nil && !rt.WireNames[attr].ReadOnly:
			open = append(open, attr)
		case known && !sameJSON(was[attr], v):
			owned = append(owned, attr)
		}
	}
	var why []string
	if len(owned) > 0 {
		why = append(why, "Only AWS sets what is changed in "+strings.Join(owned, ", ")+".")
	}
	if len(open) > 0 {
		why = append(why, "There is no value for "+strings.Join(open, ", ")+". A null takes it out.")
	}
	if len(why) == 0 {
		return nil, nil
	}
	return diagError("nothing to change", strings.Join(append(why, "Nothing was sent."), " ")), nil
}
