package server

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/ubiquex/ubx-provider-dynamic/internal/cloudformation"
	"github.com/ubiquex/ubx-provider-dynamic/internal/names"
)

// hiddenTakenOut are the attributes that a change takes out and that AWS never
// shows any of. A patch can't say that: what AWS shows doesn't have them, so
// there is nothing to remove, and it takes only a new value.
func hiddenTakenOut(prior, planned tftypes.Value, rt *cloudformation.BuiltResource) ([]string, error) {
	was, err := names.Object(prior)
	if err != nil {
		return nil, fmt.Errorf("encode prior state: %w", err)
	}
	is, err := names.Object(planned)
	if err != nil {
		return nil, fmt.Errorf("encode planned state: %w", err)
	}
	var out []string
	for _, attr := range slices.Sorted(maps.Keys(is)) {
		n := rt.WireNames[attr]
		if is[attr] == nil && was[attr] != nil && n != nil && (n.WriteOnly || n.Children.Hides() && names.OnlyHidden(was[attr], n.Children)) {
			out = append(out, attr)
		}
	}
	return out, nil
}

// fixedWhole are the parts that are in the way of a change, each by its path:
// AWS never shows the attribute that it is in and takes that only as a whole, and
// takes this part, which it can't be without, only in the create. The queue of a
// pipe from ActiveMQ is one.
func fixedWhole(prior, planned tftypes.Value, rt *cloudformation.BuiltResource) ([][]string, error) {
	was, err := names.Object(prior)
	if err != nil {
		return nil, fmt.Errorf("encode prior state: %w", err)
	}
	is, err := names.Object(planned)
	if err != nil {
		return nil, fmt.Errorf("encode planned state: %w", err)
	}
	var out [][]string
	for _, attr := range slices.Sorted(maps.Keys(is)) {
		n := rt.WireNames[attr]
		if n == nil || n.ReadOnly || n.CreateOnly || names.Same(names.ToAPI(is[attr], n.Children), names.ToAPI(was[attr], n.Children)) {
			continue
		}
		out = append(out, names.Unsendable(is[attr], n.Children, n.WriteOnly, false, attr)...)
	}
	return out, nil
}

// whyWhole is the answer to such a change.
func whyWhole(typeName string, paths [][]string) string {
	var parts, attrs []string
	for _, p := range paths {
		parts = append(parts, strings.Join(p, "."))
		attrs = append(attrs, p[0])
	}
	return fmt.Sprintf("AWS never shows %s of %s and takes it only as a whole, and it takes %s in it only in the create. This change takes a destroy and a create. Nothing was sent.",
		strings.Join(slices.Compact(attrs), ", "), typeName, strings.Join(parts, ", "))
}
