package dynserver

import (
	"slices"

	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/ubiquex/ubx-provider-dynamic/internal/names"
	"github.com/ubiquex/ubx-provider-dynamic/internal/owned"
	"github.com/ubiquex/ubx-provider-dynamic/internal/sensitive"
)

// markOwned makes what only the server sets one that nobody can set, where the
// spec doesn't say so. What the address is made from stays as it is.
func (rt *ResourceType) markOwned() {
	except := slices.Concat(rt.inPath(), resolveAttrNames(rt.CreatePathParams, rt.CreatePathParamAttr))
	for _, s := range rt.stands {
		except = append(except, s.attr)
	}
	rt.Schema.Block.Attributes = owned.Mark(rt.TypeName, rt.Schema.Block.Attributes, except, rt.Trees()...)
}

// markSecrets says which attributes are secrets.
func (rt *ResourceType) markSecrets() {
	rt.Schema.Block.Attributes, rt.Undecided = sensitive.Mark(rt.TypeName, rt.Schema.Block.Attributes, rt.Trees()...)
}

// Trees are the names in what a read shows and in what each request takes.
func (rt *ResourceType) Trees() []names.Tree {
	trees := []names.Tree{rt.Names, rt.Create.takes}
	for _, w := range append(slices.Clone(rt.Updates), rt.inOrg) {
		if w != nil {
			trees = append(trees, w.takes)
		}
	}
	return trees
}

// keepMoving gives what changes by itself the value that the state has, like the
// resourceVersion and the status of a thing in Kubernetes. ubx calls every other
// value drift, also where only the server sets it, and there would be some in
// every scan of a cluster that is at work. What has no value in the state is as the
// server shows it.
//
// The answer to a create and to a change has what the server said, so the state has
// these as they were then.
func (rt *ResourceType) keepMoving(fresh, state tftypes.Value) (tftypes.Value, error) {
	return keepIn(fresh, state, rt.Names, false)
}

func keepIn(fresh, state tftypes.Value, all names.Tree, moves bool) (tftypes.Value, error) {
	if state.IsNull() || !state.IsKnown() {
		return fresh, nil
	}
	if moves && (fresh.IsNull() || !fresh.IsKnown()) {
		return state, nil
	}
	if fresh.IsNull() || !fresh.Type().Is(tftypes.Object{}) || !fresh.Type().Equal(state.Type()) {
		if moves {
			return state, nil
		}
		return fresh, nil
	}
	var is, was map[string]tftypes.Value
	if err := fresh.As(&is); err != nil {
		return fresh, err
	}
	if err := state.As(&was); err != nil {
		return fresh, err
	}
	for attr, v := range is {
		n := all[attr]
		if had, ok := was[attr]; ok && (moves || n != nil && (n.Moves || len(n.Children) > 0)) {
			var in names.Tree
			if n != nil {
				in = n.Children
			}
			one, err := keepIn(v, had, in, moves || n.Moves)
			if err != nil {
				return fresh, err
			}
			is[attr] = one
		}
	}
	return tftypes.NewValue(fresh.Type(), is), nil
}
