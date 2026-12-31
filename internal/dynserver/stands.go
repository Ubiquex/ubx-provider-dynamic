package dynserver

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/ubiquex/ubx-provider-dynamic/internal/discoverydoc"
	"github.com/ubiquex/ubx-provider-dynamic/internal/names"
	"github.com/ubiquex/ubx-provider-dynamic/internal/settings"
)

// An attribute can be what a setting of the stack says: the project that a thing
// is in, or its namespace. The user can leave it out then. A new thing gets the one of
// the setting, and the state has it from then on, so another setting later
// changes nothing for what is there.

// stand is such an attribute.
type stand struct {
	attr    string // with a dot before one that is inside another
	setting string
	param   string // of the path of a read, or "" if only a create has it
}

// findStands makes the attributes that a setting has the value for ones that can
// be left out.
func (rt *ResourceType) findStands(attrs []*tfprotov6.SchemaAttribute) {
	provider, _, _ := strings.Cut(rt.TypeName, "_")
	add := func(param, setting, attr string, read bool) {
		if setting == "" || slices.ContainsFunc(rt.stands, func(s stand) bool { return s.attr == attr }) {
			return
		}
		can := ". It is " + where(setting) + " if it is left out, and is fixed at creation"
		if !alter(attrs, strings.Split(attr, "."), func(a *tfprotov6.SchemaAttribute) bool {
			if a.Type == nil || !a.Type.Is(tftypes.String) || !a.Required {
				return false
			}
			a.Required, a.Optional, a.Computed = false, true, true
			a.Description = strings.TrimPrefix(strings.TrimRight(a.Description, ". \n")+can, ". ")
			return true
		}) {
			return
		}
		s := stand{attr: attr, setting: setting}
		if read {
			s.param = param
		}
		rt.stands = append(rt.stands, s)
	}
	of := func(param string, renamed map[string]string) string {
		return resolveAttrNames([]string{param}, renamed)[0]
	}
	if param, setting := settings.StandsFor(provider, rt.ReadPath); slices.Contains(rt.PathParams, param) {
		add(param, setting, of(param, rt.PathParamAttr), true)
	}
	if param, setting := settings.StandsFor(provider, rt.CreatePath); slices.Contains(rt.CreatePathParams, param) {
		add(param, setting, of(param, rt.CreatePathParamAttr), false)
	}
	// Google has the project of a new bucket in the query.
	if param := discoverydoc.OwnOf(rt.CreateOperation).Query["project"]; provider == "google" && slices.Contains(rt.CreatePathParams, param) {
		add(param, "project", of(param, rt.CreatePathParamAttr), false)
	}
}

func where(setting string) string { return "the setting " + setting + " of the provider" }

// settleStands makes them fixed, whatever a body can have.
func (rt *ResourceType) settleStands() {
	for _, s := range rt.stands {
		n := at(rt.Names, strings.Split(s.attr, "."))
		if n == nil && !strings.Contains(s.attr, ".") {
			n = &names.Name{}
			rt.Names[s.attr] = n
		}
		if n != nil {
			n.ReadOnly, n.CreateOnly = false, true
		}
	}
}

// Stands are the attributes that can be left out because a setting has the value,
// and the setting of each.
func (rt *ResourceType) Stands() map[string]string {
	out := map[string]string{}
	for _, s := range rt.stands {
		out[s.attr] = s.setting
	}
	return out
}

// chosen puts what the stack says into a new thing, where the user left it out.
// unknown is that a value that isn't known is one of those: in a plan it can also
// be one that another resource gives.
func (rt *ResourceType) chosen(planned tftypes.Value, unknown bool) (tftypes.Value, error) {
	return rt.fromSettings(planned, unknown, func(stand) bool { return true })
}

// placed is a state with everything in it that the address needs. It lacks
// something only if ubx looks for a thing that it doesn't know yet.
func (rt *ResourceType) placed(state tftypes.Value) (tftypes.Value, error) {
	return rt.fromSettings(state, true, func(s stand) bool { return s.param != "" })
}

func (rt *ResourceType) fromSettings(v tftypes.Value, unknown bool, which func(stand) bool) (tftypes.Value, error) {
	if len(rt.stands) == 0 || v.IsNull() || !v.IsKnown() {
		return v, nil
	}
	var m map[string]tftypes.Value
	if err := v.As(&m); err != nil {
		return v, err
	}
	m = maps.Clone(m)
	for _, s := range rt.stands {
		is, _ := attrAt(m, s.attr)
		if !which(s) || !left(is, unknown) {
			continue
		}
		said := rt.Settings.Values().Get(s.setting)
		if said == "" {
			return v, fmt.Errorf("%s isn't set, and the stack doesn't say %s either. Set one of the two. Nothing was sent", s.attr, where(s.setting))
		}
		putAt(m, strings.Split(s.attr, "."), tftypes.NewValue(tftypes.String, said))
	}
	return tftypes.NewValue(v.Type(), m), nil
}

// left is that an attribute was left out. attrAt has the zero value for one inside an
// object that isn't there.
func left(v tftypes.Value, unknown bool) bool {
	return v.Type() == nil || v.IsNull() || unknown && !v.IsKnown()
}

// keepStands is that a change that leaves one out means the one that is there.
func (rt *ResourceType) keepStands(was, is map[string]tftypes.Value) {
	for _, s := range rt.stands {
		old, _ := attrAt(was, s.attr)
		if now, _ := attrAt(is, s.attr); left(now, true) && !left(old, true) {
			putAt(is, strings.Split(s.attr, "."), old)
		}
	}
}

// found is an imported state with where it was found, which the answer doesn't
// have.
func (rt *ResourceType) found(state tftypes.Value, params map[string]string) (tftypes.Value, error) {
	var m map[string]tftypes.Value
	if err := state.As(&m); err != nil {
		return state, err
	}
	m = maps.Clone(m)
	for _, s := range rt.stands {
		if now, _ := attrAt(m, s.attr); s.param != "" && left(now, true) {
			putAt(m, strings.Split(s.attr, "."), tftypes.NewValue(tftypes.String, params[s.param]))
		}
	}
	return tftypes.NewValue(state.Type(), m), nil
}

// putAt sets an attribute, and makes the object that it is in if there is none.
func putAt(state map[string]tftypes.Value, path []string, v tftypes.Value) {
	now, ok := state[path[0]]
	if !ok {
		return
	}
	if len(path) == 1 {
		state[path[0]] = v
		return
	}
	object, ok := now.Type().(tftypes.Object)
	if !ok {
		return
	}
	in := map[string]tftypes.Value{}
	if now.IsNull() || !now.IsKnown() {
		for name, t := range object.AttributeTypes {
			in[name] = tftypes.NewValue(t, nil)
		}
	} else if now.As(&in) != nil {
		return
	}
	in = maps.Clone(in)
	putAt(in, path[1:], v)
	state[path[0]] = tftypes.NewValue(object, in)
}

// planned is what is proposed, with what the stack says for a new thing and what
// is there for a change.
func (rt *ResourceType) planned(req *tfprotov6.PlanResourceChangeRequest) (*tfprotov6.DynamicValue, error) {
	if len(rt.stands) == 0 {
		return req.ProposedNewState, nil
	}
	proposed, err := req.ProposedNewState.Unmarshal(rt.ObjectType)
	if err != nil || proposed.IsNull() {
		return req.ProposedNewState, err
	}
	prior, err := req.PriorState.Unmarshal(rt.ObjectType)
	if err != nil {
		return nil, err
	}
	if prior.IsNull() {
		proposed, err = rt.chosen(proposed, false)
	} else {
		var was, is map[string]tftypes.Value
		if err := prior.As(&was); err != nil {
			return nil, err
		}
		if err := proposed.As(&is); err != nil {
			return nil, err
		}
		is = maps.Clone(is)
		rt.keepStands(was, is)
		proposed = tftypes.NewValue(proposed.Type(), is)
	}
	if err != nil {
		return nil, err
	}
	out, err := tfprotov6.NewDynamicValue(rt.ObjectType, proposed)
	return &out, err
}
