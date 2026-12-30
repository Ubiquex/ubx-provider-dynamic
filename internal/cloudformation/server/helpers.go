package server

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/ubiquex/ubx-provider-dynamic/internal/cloudformation"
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

// objectAsMap converts an object Value into a snake_case-keyed
// map[string]any, skipping Unknown (Computed, not yet known) attributes
// entirely and preserving null ones as a nil entry.
//
// The per-attribute skip has to happen BEFORE wire.ToJSON is reached, and
// that ordering is the whole point of this function. ToJSON recurses into
// an object and refuses the first unknown field it meets, so converting a
// whole planned object in one call cannot skip anything: on a create,
// every Computed attribute absent from config is unknown by design (ubx's
// own ctyvalue.go marks it so, standard planning semantics), and the
// primary identifier is Computed on essentially every CCAPI resource.
// desiredStateJSON did convert wholesale and filtered Computed attributes
// afterwards, one step too late, so `ubx ship` could not create any AWS
// resource carrying a computed attribute -- 96% of them -- failing with
// `create resource: encode planned state: wire: field "queue_url": wire:
// cannot serialize an unknown value to JSON`.
//
// Unknown only, and NOT null, which is the one place this deliberately
// differs from smithy/server's own stateAsMap and dynserver's own
// requestBody. Those two build a request body, where a null attribute
// means "do not send this field" and dropping it is right. buildPatch
// builds an RFC 6902 patch, where a planned null against a non-null prior
// means "remove this field" and is only detectable because the key is
// present with a nil value -- dropping nulls here would silently stop
// emitting every remove operation, turning "unset this attribute" into a
// no-op. wire.ToJSON already renders a null as nil, so preserving them
// costs nothing beyond not skipping them. desiredStateJSON does want
// nulls gone and drops them itself, one line later, exactly as before.
func objectAsMap(v tftypes.Value) (map[string]any, error) {
	var m map[string]tftypes.Value
	if err := v.As(&m); err != nil {
		return nil, fmt.Errorf("value is not an object: %w", err)
	}
	out := make(map[string]any, len(m))
	for name, attr := range m {
		if !attr.IsKnown() {
			continue
		}
		jv, err := wire.ToJSON(attr)
		if err != nil {
			return nil, fmt.Errorf("field %q: %w", name, err)
		}
		out[name] = jv
	}
	return out, nil
}

// desiredStateJSON is what a create sends: every property that has a value and
// that AWS doesn't set itself.
func desiredStateJSON(planned tftypes.Value, rt *cloudformation.BuiltResource) (string, error) {
	m, err := objectAsMap(planned)
	if err != nil {
		return "", fmt.Errorf("encode planned state: %w", err)
	}
	b, err := json.Marshal(rekeyToReal(m, rt.WireNames))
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
	priorMap, err := objectAsMap(prior)
	if err != nil {
		return "", fmt.Errorf("encode prior state: %w", err)
	}
	plannedMap, err := objectAsMap(planned)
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
		value := rekeyToReal(after, patchable(n.Children, n.WriteOnly, false))
		switch {
		case after == nil && before != nil:
			ops = append(ops, op{Op: "remove", Path: "/" + n.Real})
		case after == nil || sameJSON(rekeyToReal(after, n.Children), rekeyToReal(before, n.Children)):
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

func sameJSON(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

// rekeyToReal gives the keys of a value the names that AWS has for them. A value
// without names stays as it is.
//
// A property that is null is one that nobody set: every attribute of an object
// has a value on the way here, set or not. AWS takes no null for it, so it is
// left out. Where a user writes a null in a value without names, it stays.
//
// What only AWS sets is left out too, and only that: the rest of an object that
// has such a property inside is sent.
func rekeyToReal(v any, names cloudformation.WireNames) any {
	if len(names) == 0 {
		return v
	}
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			if n := names[k]; n != nil && val != nil && !n.ReadOnly {
				out[n.Real] = rekeyToReal(val, n.Children)
			}
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, e := range t {
			out[i] = rekeyToReal(e, names)
		}
		return out
	}
	return v
}

// rekeyToSnake is the way back. It leaves out what AWS answers with and the
// schema doesn't have.
func rekeyToSnake(v any, names cloudformation.WireNames) any {
	if len(names) == 0 {
		return v
	}
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for attr, n := range names {
			if val, ok := t[n.Real]; ok {
				out[attr] = rekeyToSnake(val, n.Children)
			}
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, e := range t {
			out[i] = rekeyToSnake(e, names)
		}
		return out
	}
	return v
}
