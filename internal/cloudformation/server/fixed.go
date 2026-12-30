package server

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/ubiquex/ubx-provider-dynamic/internal/cloudformation"
	"github.com/ubiquex/ubx-provider-dynamic/internal/names"
)

// refuseFixed is the answer to a change of something that is fixed at
// creation. AWS would refuse it, and without it the change would look done.
//
// The state has no value for one that AWS never shows if the resource wasn't
// created with it here. Then nobody can say whether this is a change at all.
func refuseFixed(rt *cloudformation.BuiltResource, paths [][]string, prior tftypes.Value) []*tfprotov6.Diagnostic {
	was, _ := names.Object(prior)
	var fixed, open []string
	for _, p := range paths {
		name := strings.Join(p, ".")
		fixed = append(fixed, name)
		if names.HiddenAndUnset(was, p, rt.WireNames) {
			open = append(open, name)
		}
	}
	text := fmt.Sprintf("AWS takes %s only in the create of %s. This change takes a destroy and a create. Nothing was sent.", strings.Join(fixed, ", "), rt.TypeName)
	if len(open) > 0 {
		text += fmt.Sprintf(" AWS never shows %s, and the state has no value for it. If the resource has this value already, leave it out here.", strings.Join(open, ", "))
	}
	return diagError("fixed at creation", text)
}

// nothingSent is the answer to a change that leaves nothing to send. It is
// only an error if the planned state is another one than the prior state.
func nothingSent(prior, planned tftypes.Value, rt *cloudformation.BuiltResource) ([]*tfprotov6.Diagnostic, error) {
	was, err := names.Object(prior)
	if err != nil {
		return nil, fmt.Errorf("encode prior state: %w", err)
	}
	is, err := names.Object(planned)
	if err != nil {
		return nil, fmt.Errorf("encode planned state: %w", err)
	}
	var owned, open []string
	for _, attr := range slices.Sorted(maps.Keys(rt.WireNames)) {
		v, known := is[attr]
		switch {
		case !known && was[attr] != nil && !rt.WireNames[attr].ReadOnly:
			open = append(open, attr)
		case known && !names.Same(was[attr], v):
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
