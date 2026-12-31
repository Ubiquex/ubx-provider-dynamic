package server

import (
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/ubiquex/ubx-provider-dynamic/internal/settings"
)

const queue = `{"typeName": "AWS::Test::Queue",
 "handlers": {"create": {}, "read": {}, "update": {}, "delete": {}, "list": {}},
 "properties": {"Name": {"type": "string"}, "Region": {"type": "string"}, "Delay": {"type": "integer"}},
 "createOnlyProperties": ["/properties/Name"], "primaryIdentifier": ["/properties/Name"]}`

// says gives the server a region, as ubx does.
func (x *service) says(region string) {
	x.t.Helper()
	typ := settings.Schema("aws").ValueType()
	dv, err := tfprotov6.NewDynamicValue(typ, tftypes.NewValue(typ, map[string]tftypes.Value{
		"region": tftypes.NewValue(tftypes.String, region), "account_id": tftypes.NewValue(tftypes.String, nil)}))
	if err != nil {
		x.t.Fatal(err)
	}
	x.s.Settings = settings.New("aws")
	if resp, err := x.s.ConfigureProvider(x.t.Context(), &tfprotov6.ConfigureProviderRequest{Config: &dv}); err != nil || len(resp.Diagnostics) > 0 {
		x.t.Fatal(resp, err)
	}
}

// in checks that the requests since the last call all went to a region.
func (x *service) in(region string) {
	x.t.Helper()
	if len(x.went) == 0 || slices.ContainsFunc(x.went, func(r string) bool { return r != region }) {
		x.t.Errorf("the requests went to %v, want %s", x.went, region)
	}
	x.went = nil
}

func (x *service) asks(prior, planned object) *tfprotov6.PlanResourceChangeResponse {
	x.t.Helper()
	resp, err := x.s.PlanResourceChange(x.t.Context(), &tfprotov6.PlanResourceChangeRequest{TypeName: x.rt.ResourceTypeName, PriorState: x.value(prior), ProposedNewState: x.value(planned)})
	if err != nil {
		x.t.Fatal(err)
	}
	return resp
}

// A resource is made in the region of the stack, or in the one that it says, and
// everything after that goes where it was made.
func TestTheRegionOfAResource(t *testing.T) {
	x := newService(t, queue)
	x.s.CCAPI.Rest.BaseURL += "/{region}"
	x.says("eu-central-1")

	state := x.must(nil, object{"name": "a", "region": "mine"})
	x.in("eu-central-1")
	equal(t, "the state", state, object{"name": "a", "region": "mine", "delay": 1, "aws_region": "eu-central-1"})
	if log := x.Log(); strings.Contains(log[0].Body, "eu-central-1") || !strings.Contains(log[0].Body, `\"Region\":\"mine\"`) {
		t.Errorf("AWS got %s", log[0].Body)
	}

	// Another region for what comes next.
	x.says("ap-southeast-2")
	equal(t, "a read", x.read(state), state)
	x.in("eu-central-1")
	next := object{"name": "a", "region": "mine", "delay": 5}
	if resp := x.asks(state, next); len(resp.Diagnostics)+len(resp.RequiresReplace) > 0 {
		t.Errorf("a change that says no region has the plan %+v", resp)
	}
	state = x.must(state, next)
	x.in("eu-central-1")
	equal(t, "the region after a change", state["aws_region"], "eu-central-1")

	moved := state.with(object{"aws_region": "ap-southeast-2"})
	if got := x.asks(state, moved).RequiresReplace; len(got) != 1 || !strings.Contains(got[0].String(), "aws_region") {
		t.Errorf("a plan with another region has %v in RequiresReplace", got)
	}
	if _, no := x.apply(state, moved); !strings.Contains(no, "takes aws_region only in the create") {
		t.Errorf("another region says %q", no)
	}
	if len(x.went) > 0 {
		t.Errorf("a change that is refused went to %v", x.went)
	}
	resp, err := x.s.ApplyResourceChange(t.Context(), &tfprotov6.ApplyResourceChangeRequest{
		TypeName: x.rt.ResourceTypeName, PriorState: x.value(state), PlannedState: x.value(nil), PlannedPrivate: plannedPrivateMarker})
	if err != nil || len(resp.Diagnostics) > 0 {
		t.Error(resp, err)
	}
	x.in("eu-central-1")

	other := x.must(nil, object{"name": "b", "aws_region": "us-west-2"})
	x.in("us-west-2")
	equal(t, "the region of the other one", other["aws_region"], "us-west-2")

	// A state from before there were regions in it is in the one of the stack, and
	// so is what ubx looks for without knowing where it is.
	x.says("us-west-2")
	equal(t, "a read without a region", x.read(object{"name": "b"}), other)
	x.in("us-west-2")

	for _, wrong := range []string{"Oregon", "us-west-2.example.com/"} {
		if resp := x.asks(nil, object{"name": "c", "aws_region": wrong}); len(resp.Diagnostics) == 0 {
			t.Errorf("a plan takes the region %s", wrong)
		}
		if _, no := x.apply(nil, object{"name": "c", "aws_region": wrong}); !strings.Contains(no, "it has to be a region of AWS") {
			t.Errorf("the region %s says %q", wrong, no)
		}
	}
	if len(x.went) > 0 {
		t.Errorf("a wrong region went to %v", x.went)
	}
}
