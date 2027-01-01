package circle

import (
	"encoding/json"
	"fmt"
	"maps"
	"math/big"
	"regexp"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/ubiquex/ubx-provider-dynamic/internal/standin"
)

// problem is a value that the schema has no place for.
type problem struct {
	text string
	path []string
}

func (p problem) Error() string { return p.text }

// planned is the planned state of a create, as ubx sends it: what the user
// wrote, unknown for what the provider says it computes, and null for the rest.
// written has the values by the name of the attribute.
func planned(s schema, written map[string]any) (tftypes.Value, error) {
	out := make(map[string]tftypes.Value, len(s.attributes))
	for _, a := range s.attributes {
		v, ok := written[a.name]
		switch {
		case ok:
			val, err := toValue(a.typ, v, a.name)
			if err != nil {
				return tftypes.Value{}, err
			}
			out[a.name] = val
		case a.computed:
			out[a.name] = tftypes.NewValue(a.typ, tftypes.UnknownValue)
		default:
			out[a.name] = tftypes.NewValue(a.typ, nil)
		}
	}
	return tftypes.NewValue(s.object, out), nil
}

// attrFor is the attribute for a name of the spec. The provider writes names
// its own way, and here only the letters count.
func attrFor[T any](attrs map[string]T, name string) (string, bool) {
	if _, ok := attrs[name]; ok {
		return name, true
	}
	if name == "AwsRegion" { // of two types of Chime. aws_region is the provider's own
		for a := range attrs {
			if strings.HasSuffix(a, "_aws_region") {
				return a, true
			}
		}
	}
	var found []string
	for a := range attrs {
		if standin.Letters(a) == standin.Letters(name) {
			found = append(found, a)
		}
	}
	slices.Sort(found)
	if len(found) == 0 {
		return "", false
	}
	return found[0], true
}

// toValue is a value of a request body as the schema has it.
func toValue(t tftypes.Type, v any, at string) (tftypes.Value, error) {
	wrong := func() (tftypes.Value, error) {
		return tftypes.Value{}, problem{fmt.Sprintf("the schema has %s as %s, and the API takes %s", at, t, jsonOf(v)), steps(at)}
	}
	if v == nil {
		return tftypes.NewValue(t, nil), nil
	}
	switch {
	case t.Is(tftypes.DynamicPseudoType):
		return implied(v), nil
	case t.Is(tftypes.String):
		switch v := v.(type) {
		case string:
			return tftypes.NewValue(t, v), nil
		case json.Number:
			return tftypes.NewValue(t, v.String()), nil
		}
		return wrong()
	case t.Is(tftypes.Number):
		n, ok := v.(json.Number)
		if s, isText := v.(string); isText { // a number in a path
			n, ok = json.Number(s), true
		}
		f, _, err := big.ParseFloat(n.String(), 10, 512, big.ToNearestEven)
		if !ok || err != nil {
			return wrong()
		}
		return tftypes.NewValue(t, f), nil
	case t.Is(tftypes.Bool):
		if b, ok := v.(bool); ok {
			return tftypes.NewValue(t, b), nil
		}
		return wrong()
	}
	if el := elementOf(t); el != nil {
		l, ok := v.([]any)
		if !ok {
			return wrong()
		}
		out := make([]tftypes.Value, len(l))
		for i, e := range l {
			val, err := toValue(el, e, fmt.Sprintf("%s[%d]", at, i))
			if err != nil {
				return tftypes.Value{}, err
			}
			out[i] = val
		}
		return tftypes.NewValue(t, out), nil
	}
	m, ok := v.(map[string]any)
	if !ok {
		return wrong()
	}
	out := map[string]tftypes.Value{}
	switch t := t.(type) {
	case tftypes.Map:
		for k, e := range m {
			val, err := toValue(t.ElementType, e, at+"."+k)
			if err != nil {
				return tftypes.Value{}, err
			}
			out[k] = val
		}
	case tftypes.Object:
		for k, e := range m {
			name, ok := attrFor(t.AttributeTypes, k)
			if !ok {
				return tftypes.Value{}, problem{fmt.Sprintf("the schema has no attribute for %s.%s", at, k), steps(at + "." + k)}
			}
			val, err := toValue(t.AttributeTypes[name], e, at+"."+k)
			if err != nil {
				return tftypes.Value{}, err
			}
			out[name] = val
		}
		for name, typ := range t.AttributeTypes {
			if _, ok := out[name]; !ok {
				out[name] = tftypes.NewValue(typ, nil)
			}
		}
	default:
		return wrong()
	}
	return tftypes.NewValue(t, out), nil
}

func jsonOf(v any) string {
	out, _ := json.Marshal(v)
	return string(out)
}

var index = regexp.MustCompile(`\[\d+\]`)

// steps are the names in a path like rules[0].name.
func steps(at string) []string { return strings.Split(index.ReplaceAllString(at, ""), ".") }

func elementOf(t tftypes.Type) tftypes.Type {
	switch t := t.(type) {
	case tftypes.List:
		return t.ElementType
	case tftypes.Set:
		return t.ElementType
	}
	return nil
}

// implied is a value whose type the schema leaves open, with the type that it
// has by itself.
func implied(v any) tftypes.Value {
	switch v := v.(type) {
	case string:
		return tftypes.NewValue(tftypes.String, v)
	case bool:
		return tftypes.NewValue(tftypes.Bool, v)
	case json.Number:
		f, _, _ := big.ParseFloat(v.String(), 10, 512, big.ToNearestEven)
		return tftypes.NewValue(tftypes.Number, f)
	case []any:
		out, types := make([]tftypes.Value, len(v)), make([]tftypes.Type, len(v))
		for i, e := range v {
			out[i] = implied(e)
			types[i] = out[i].Type()
		}
		return tftypes.NewValue(tftypes.Tuple{ElementTypes: types}, out)
	case map[string]any:
		out, types := map[string]tftypes.Value{}, map[string]tftypes.Type{}
		for k, e := range v {
			out[k] = implied(e)
			types[k] = out[k].Type()
		}
		return tftypes.NewValue(tftypes.Object{AttributeTypes: types}, out)
	}
	return tftypes.NewValue(tftypes.DynamicPseudoType, nil)
}

// plain is a value of a state as JSON has it. A null in it is left out.
func plain(v tftypes.Value) any {
	if v.IsNull() || !v.IsKnown() {
		return nil
	}
	var s string
	if v.As(&s) == nil {
		return s
	}
	var b bool
	if v.As(&b) == nil {
		return b
	}
	var f big.Float
	if v.As(&f) == nil {
		return json.Number(f.Text('f', -1))
	}
	var l []tftypes.Value
	if v.As(&l) == nil {
		out := make([]any, len(l))
		for i, e := range l {
			out[i] = plain(e)
		}
		return out
	}
	var m map[string]tftypes.Value
	if v.As(&m) == nil {
		out := map[string]any{}
		for k, e := range m {
			if p := plain(e); p != nil {
				out[k] = p
			}
		}
		return out
	}
	return nil
}

// valueAt is the value in a state for a property of the body.
func valueAt(state tftypes.Value, path []string) (tftypes.Value, bool) {
	for _, name := range path {
		var m map[string]tftypes.Value
		if state.IsNull() || !state.IsKnown() || state.As(&m) != nil {
			return tftypes.Value{}, false
		}
		a, ok := attrFor(m, name)
		if !ok {
			return tftypes.Value{}, false
		}
		state = m[a]
	}
	return state, true
}

// with is the state with another value for a property of the body.
func with(state tftypes.Value, path []string, v any) (tftypes.Value, error) {
	if len(path) == 0 {
		return toValue(state.Type(), v, "")
	}
	var m map[string]tftypes.Value
	if state.IsNull() {
		obj, ok := state.Type().(tftypes.Object)
		if !ok {
			return tftypes.Value{}, problem{fmt.Sprintf("the schema has no place for %s", path[0]), path}
		}
		m = map[string]tftypes.Value{}
		for name, t := range obj.AttributeTypes {
			m[name] = tftypes.NewValue(t, nil)
		}
	} else if err := state.As(&m); err != nil {
		return tftypes.Value{}, problem{fmt.Sprintf("the schema has no place for %s", path[0]), path}
	}
	m = maps.Clone(m) // As gives the map of the value itself
	name, ok := attrFor(m, path[0])
	if !ok {
		return tftypes.Value{}, problem{fmt.Sprintf("the schema has no attribute for %s", path[0]), path}
	}
	inner := m[name]
	if obj, ok := state.Type().(tftypes.Object); ok && obj.AttributeTypes[name].Is(tftypes.DynamicPseudoType) && len(path) == 1 {
		m[name] = implied(v)
	} else {
		next, err := with(inner, path[1:], v)
		if err != nil {
			return tftypes.Value{}, err
		}
		m[name] = next
	}
	return tftypes.NewValue(state.Type(), m), nil
}
