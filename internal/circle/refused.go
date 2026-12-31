package circle

import (
	"encoding/json"

	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/ubiquex/ubx-provider-dynamic/internal/standin"
)

// Every apply of the circle is compared with the requests that the API got
// (provider.send). What is here makes more of them end with an error, each in
// another place. How they end isn't looked at.

const (
	denied   = "the login has no right to do this"
	notThere = "what it is in does not exist"
)

// refusedCreates are creates that don't get far. Afterwards the API is as it was.
func (r *round) refusedCreates(plan tftypes.Value) {
	null := tftypes.NewValue(r.schema.object, nil)
	none := map[string]tftypes.Value{}
	for name, t := range r.schema.object.AttributeTypes {
		none[name] = tftypes.NewValue(t, nil)
	}
	r.api.Deny(standin.Deny{Writes: true, Text: denied})
	r.p.apply(r.ctx, r.def.name, null, tftypes.NewValue(r.schema.object, none)) // nothing is set
	r.p.apply(r.ctx, r.def.name, null, plan)
	if r.def.method == "PUT" { // it reads first
		for _, text := range []string{denied, notThere} {
			r.api.Deny(standin.Deny{Reads: true, Writes: true, Text: text})
			r.p.apply(r.ctx, r.def.name, null, plan)
		}
	}
	r.api.Reset()
}

// refusedChanges are changes and deletes that the API refuses, or that the
// provider does. Afterwards the thing is as it was.
func (r *round) refusedChanges(state tftypes.Value) {
	null := tftypes.NewValue(r.schema.object, nil)
	all := map[string]tftypes.Value{}
	if state.As(&all) != nil {
		return
	}
	r.p.apply(r.ctx, r.def.name, state, state) // nothing is another

	// A change of each thing that is there, which is allowed for some.
	var next []tftypes.Value
	for _, is := range leaves(r.in.Body, nil) {
		var v any
		switch was := is.Value.(type) {
		case string:
			v = was + "3"
		case bool:
			v = !was
		case json.Number:
			v = json.Number(was.String() + "3")
		default:
			continue
		}
		if to, err := with(state, is.Path, v); err == nil {
			next = append(next, to)
		}
	}
	next = append(next, null)
	for _, d := range []standin.Deny{{Writes: true, Text: denied}, {Reads: true, Writes: true, Text: denied}} {
		if _, aws := r.api.(*standin.Controlled); aws && d.Reads {
			continue // it reads nothing before
		}
		for _, to := range next {
			r.api.Deny(d)
			r.p.apply(r.ctx, r.def.name, state, to)
		}
	}
	r.api.Deny(standin.Deny{})

	// A delete that was never planned.
	req, err := r.p.request("ApplyResourceChange", r.def.name, map[string]tftypes.Value{"prior_state": state, "planned_state": null, "config": null})
	if err == nil {
		r.p.send(r.ctx, r.def.name, req, nil)
	}
}
