package names

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/ubiquex/ubx-provider-dynamic/internal/wire"
)

// FixedChanges are the properties that the API takes only in a create and that
// planned has another value for, each by its path. A list that has such a
// property in its elements stands for them.
//
// An attribute that isn't fully known yet doesn't count. A plan can have one,
// and an apply has the value.
func FixedChanges(prior, planned tftypes.Value, names Tree) ([][]string, error) {
	was, err := Object(prior)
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
	return fixedInside(was, is, names, nil), nil
}

func fixedInside(was, is any, names Tree, at []string) [][]string {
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
	names = names.For(x, y)
	var out [][]string
	for _, attr := range slices.Sorted(maps.Keys(names)) {
		n, here := names[attr], append(slices.Clone(at), attr)
		switch {
		case n.ReadOnly:
		case !n.CreateOnly:
			out = append(out, fixedInside(x[attr], y[attr], n.Children, here)...)
		case !Same(ToAPI(x[attr], n.Children), ToAPI(y[attr], n.Children)):
			out = append(out, here)
		}
	}
	return out
}

// fixedPart is what is fixed at creation in a value, as text.
func fixedPart(v any, names Tree) string {
	raw, _ := json.Marshal(onlyFixed(v, names))
	return string(raw)
}

func onlyFixed(v any, names Tree) any {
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
		for attr, n := range names.For(v) {
			switch e := v[attr]; {
			case e == nil || n.ReadOnly:
			case n.CreateOnly:
				out[attr] = ToAPI(e, n.Children)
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

// NothingSent says why a change that leaves nothing to send isn't done, or
// nothing if the planned state is the same as the prior one. who is what the
// API is called.
func NothingSent(prior, planned tftypes.Value, names Tree, who string) (string, error) {
	was, err := Object(prior)
	if err != nil {
		return "", fmt.Errorf("encode prior state: %w", err)
	}
	is, err := Object(planned)
	if err != nil {
		return "", fmt.Errorf("encode planned state: %w", err)
	}
	var owned, open []string
	for _, attr := range slices.Sorted(maps.Keys(names)) {
		v, known := is[attr]
		switch {
		case !known && was[attr] != nil && !names[attr].ReadOnly:
			open = append(open, attr)
		case known && !Same(was[attr], v):
			owned = append(owned, attr)
		}
	}
	var why []string
	if len(owned) > 0 {
		why = append(why, "Only "+who+" sets what is changed in "+strings.Join(owned, ", ")+".")
	}
	if len(open) > 0 {
		why = append(why, "There is no value for "+strings.Join(open, ", ")+". A null takes it out.")
	}
	if len(why) == 0 {
		return "", nil
	}
	return strings.Join(append(why, "Nothing was sent."), " "), nil
}
