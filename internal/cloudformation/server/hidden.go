package server

import (
	"fmt"
	"maps"
	"slices"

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
