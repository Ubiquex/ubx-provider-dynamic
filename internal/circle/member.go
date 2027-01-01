package circle

import (
	"reflect"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/ubiquex/ubx-provider-dynamic/internal/standin"
)

// guarding is a stand-in that has policies.
type guarding interface {
	Guarded(read string) bool
	Policies() map[string]map[string]any
	Meddle(n int)
	TakeAway()
}

// member is the circle of one member with one role in a policy of Google. Others have
// rights in the same policy, and somebody gives another one just before the first two
// writes. In the end all of that is still there.
//
// The full round has a condition, if the policy can have one.
func (r *round) member(g guarding) Result {
	// Somebody writes the address in capitals, and Google shows it in small letters.
	body := map[string]any{"role": "roles/viewer", "member": "serviceAccount:App@made-up.iam.gserviceaccount.com"}
	if _, ok := r.schema.object.AttributeTypes["condition"]; ok && r.full {
		body["condition"] = map[string]any{"title": "at night", "description": "for the night shift", "expression": "request.time.getHours() < 6"}
	}
	written := map[string]any{}
	for name, v := range body {
		written[name] = v
	}
	for name, v := range r.in.Path {
		written[pathAttribute(r.schema.object.AttributeTypes, name)] = v
	}
	for _, s := range r.def.stands {
		if swap(written, s.at, s.another); !r.full {
			written = without(written, s.at)
		}
	}
	r.in.Body = body
	null := tftypes.NewValue(r.schema.object, nil)
	plan, err := planned(r.schema, written)
	if err != nil {
		return r.stop(Create, NoAttribute, "%v", err)
	}
	if !r.full {
		if n, err := r.lose(plan); n != 1 || err != nil {
			return r.stop(Create, Twice, "the answer to a write was lost, and there were %d. The provider says %v", n, err)
		}
		r.refusedCreates(plan)
	}

	gone := func(step Step, state tftypes.Value) bool {
		got, err := r.p.read(r.ctx, r.def.name, state)
		if err != nil {
			r.failed(step, err)
			return false
		}
		if !got.IsNull() {
			r.stop(step, Lost, "the read finds a right that nobody has")
		}
		return got.IsNull()
	}
	// The plan doesn't know yet what a setting stands for, and a read does.
	if !gone(Create, plan) {
		return r.out
	}
	before := g.Policies()

	g.Meddle(2)
	made, err := r.p.apply(r.ctx, r.def.name, null, plan)
	if err != nil {
		return r.failed(Create, err)
	}
	first, stopped := r.look(Read, made)
	if stopped {
		return r.out
	}
	if !first.Equal(made) {
		return r.stop(Read, Lost, "the read isn't what the create made")
	}
	for name, v := range body {
		if is, _ := valueAt(first, []string{name}); !reflect.DeepEqual(plain(is), v) {
			return r.stop(Read, Lost, "%s is %v, and it was %v", name, plain(is), v)
		}
	}
	if wrong := r.stood(first); wrong != "" {
		return r.stop(Read, Unstood, "%s", wrong)
	}
	if body["condition"] == nil { // ubx records what has a value
		r.def.identity = slices.DeleteFunc(slices.Clone(r.def.identity), func(at string) bool { return strings.HasPrefix(at, "condition.") })
	}
	only, err := r.only(first)
	if err != nil {
		return r.stop(ReadAgain, unclear, "%v", err)
	}
	adopted, stopped := r.look(ReadAgain, only)
	if stopped {
		return r.out
	}
	if !adopted.Equal(first) {
		return r.stop(ReadAgain, Unadopted, "with what identifies it alone, a read shows something else")
	}

	had := writes(r.api.Log())
	_, err = r.p.apply(r.ctx, r.def.name, null, plan)
	if n := writes(r.api.Log()) - had; n > 0 || err == nil || !strings.Contains(err.Error(), "adopt it") {
		return r.stop(ReadAgain, Taken, "a second create sent %d writes and says: %v", n, err)
	}
	if !r.full {
		r.refusedChanges(first)
	}
	if r.unchanged(first, NoChange) {
		return r.out
	}
	for _, p := range before {
		p["bindings"] = append(p["bindings"].([]any), standin.Meddled(), standin.Meddled())
	}
	if after := g.Policies(); !reflect.DeepEqual(before, after) {
		return r.stop(Delete, Disturbed, "the policy was %v, and it is %v", before, after)
	}

	// Somebody takes it away by hand. A read says so, and a destroy is done.
	if _, err = r.p.apply(r.ctx, r.def.name, null, plan); err != nil {
		return r.failed(Create, err)
	}
	g.TakeAway()
	if !gone(ReadDeleted, first) || r.remove(first) {
		return r.out
	}
	return r.stop(Changing, NoChange, "a right is fixed at creation")
}
