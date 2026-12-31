package server

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/ubiquex/ubx-provider-dynamic/internal/cloudformation"
	"github.com/ubiquex/ubx-provider-dynamic/internal/names"
	"github.com/ubiquex/ubx-provider-dynamic/internal/wire"
)

// extractIdentifier builds CCAPI's own real, single Identifier string
// from v's own primary-identifier attribute(s) -- a plain value for a
// single real primary identifier, or the real, documented "|"-joined
// form (in the resource's own declared order) for a compound one (see
// GetResourceInput.Identifier's own real botocore documentation, quoted
// in ccapi's own doc comment).
func extractIdentifier(v tftypes.Value, rt *cloudformation.BuiltResource) (string, error) {
	if len(rt.PrimaryIdentifier) == 0 {
		return "", fmt.Errorf("resource %s has no known primary identifier", rt.TypeName)
	}
	parts := make([]string, 0, len(rt.PrimaryIdentifier))
	for _, path := range rt.PrimaryIdentifier {
		at := v
		for i, attr := range path {
			var m map[string]tftypes.Value
			if err := at.As(&m); err != nil {
				return "", fmt.Errorf("primary identifier attribute %q: what it is in is not an object: %w", strings.Join(path, "."), err)
			}
			next, ok := m[attr]
			if !ok || next.IsNull() || !next.IsKnown() {
				return "", fmt.Errorf("primary identifier attribute %q is not set", strings.Join(path[:i+1], "."))
			}
			at = next
		}
		s, err := attrToString(at)
		if err != nil {
			return "", fmt.Errorf("primary identifier attribute %q: %w", strings.Join(path, "."), err)
		}
		parts = append(parts, s)
	}
	return strings.Join(parts, "|"), nil
}

func attrToString(v tftypes.Value) (string, error) {
	if v.Type().Is(tftypes.String) {
		var s string
		if err := v.As(&s); err != nil {
			return "", err
		}
		return s, nil
	}
	j, err := wire.ToJSON(v)
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(j)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// desiredStateJSON is what a create sends: every property that has a value and
// that AWS doesn't set itself.
func desiredStateJSON(planned tftypes.Value, rt *cloudformation.BuiltResource) (string, error) {
	m, err := names.Object(planned)
	if err != nil {
		return "", fmt.Errorf("encode planned state: %w", err)
	}
	delete(m, cloudformation.Region)
	b, err := json.Marshal(names.ToAPI(m, rt.WireNames))
	if err != nil {
		return "", fmt.Errorf("marshal desired state: %w", err)
	}
	return string(b), nil
}

// buildPatch is the patch from prior to planned, "[]" if there is nothing to
// send. What is fixed at creation has no place in it: applyUpdate has refused
// a change of it by then.
//
// An attribute that is unknown gives no operation: it is a value that AWS
// decides, and never one to send.
//
// AWS applies the patch to what it shows. What it never shows isn't there, so
// it takes only an add for it, and says so ("writeOnlyProperties [...] can only
// be updated using 'add' operation"). An add of something that is there replaces
// it (RFC 6902, 4.1). Such a value is sent if it changed, or something else in
// the same attribute did: the attribute is sent as a whole, and without the
// value AWS would take it for one that was taken out.
func buildPatch(prior, planned tftypes.Value, rt *cloudformation.BuiltResource) (string, error) {
	priorMap, err := names.Object(prior)
	if err != nil {
		return "", fmt.Errorf("encode prior state: %w", err)
	}
	plannedMap, err := names.Object(planned)
	if err != nil {
		return "", fmt.Errorf("encode planned state: %w", err)
	}

	type op struct {
		Op    string `json:"op"`
		Path  string `json:"path"`
		Value any    `json:"value,omitempty"`
	}
	ops := []op{} // a nil slice would become null, and that is no patch

	for _, attr := range slices.Sorted(maps.Keys(plannedMap)) {
		n := rt.WireNames[attr]
		if n == nil || n.ReadOnly || n.CreateOnly {
			continue
		}
		before, after := priorMap[attr], plannedMap[attr]
		value := names.ToAPI(after, names.Patchable(n.Children, n.WriteOnly, false))
		switch {
		case after == nil && before != nil:
			ops = append(ops, op{Op: "remove", Path: "/" + n.Real})
		case after == nil || names.Same(names.ToAPI(after, n.Children), names.ToAPI(before, n.Children)):
		case before == nil || n.WriteOnly || n.Children.Hides():
			ops = append(ops, op{Op: "add", Path: "/" + n.Real, Value: value})
		default:
			ops = append(ops, op{Op: "replace", Path: "/" + n.Real, Value: value})
		}
	}

	b, err := json.Marshal(ops)
	if err != nil {
		return "", fmt.Errorf("marshal patch document: %w", err)
	}
	return string(b), nil
}
