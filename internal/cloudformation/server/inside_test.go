package server

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/ubiquex/ubx-provider-dynamic/internal/cloudformation"
	"github.com/ubiquex/ubx-provider-dynamic/internal/cloudformation/ccapi"
	"github.com/ubiquex/ubx-provider-dynamic/internal/standin"
	"github.com/ubiquex/ubx-provider-dynamic/internal/unsent"
	"github.com/ubiquex/ubx-provider-dynamic/internal/wire"
)

// These tests are about what is inside a property: lists, maps and objects.
// What the provider sends goes to the strict stand-in for Cloud Control.

const serviceSchema = `{"typeName": "AWS::Test::Service",
 "handlers": {"create": {}, "read": {}, "update": {}, "delete": {}, "list": {}},
 "properties": {
  "Arn": {"type": "string"},
  "Name": {"type": "string"},
  "Tags": {"type": "array", "items": {"$ref": "#/definitions/Tag"}},
  "Variables": {"type": "object"},
  "Source": {"type": "object", "oneOf": [{"$ref": "#/definitions/Image"}, {"$ref": "#/definitions/Bucket"}]},
  "Network": {"$ref": "#/definitions/Network"}},
 "definitions": {
  "Tag": {"type": "object", "properties": {"Key": {"type": "string"}, "Value": {"type": "string"}}, "required": ["Key", "Value"]},
  "Image": {"type": "object", "properties": {"ImageURI": {"type": "string"}}, "required": ["ImageURI"]},
  "Bucket": {"type": "object", "properties": {"S3Bucket": {"type": "string"}, "Grants": {"type": "array", "items": {"$ref": "#/definitions/Tag"}}}, "required": ["S3Bucket"]},
  "Network": {"type": "object", "properties": {
    "SubnetIds": {"type": "array", "items": {"type": "string"}},
    "Port": {"type": "integer"},
    "Zone": {"type": "string"},
    "HostName": {"type": "string"},
    "Rules": {"type": "array", "items": {"$ref": "#/definitions/Rule"}}}},
  "Rule": {"type": "object", "properties": {"FromPort": {"type": "integer"}, "ToPort": {"type": "integer"}, "Hosts": {"type": "array", "items": {"type": "string"}}, "RuleId": {"type": "string"}}}},
 "readOnlyProperties": ["/properties/Arn", "/properties/Network/HostName", "/properties/Network/Rules/*/RuleId"],
 "createOnlyProperties": ["/properties/Arn", "/properties/Name", "/properties/Network/Zone", "/properties/Network/Rules/*/FromPort"],
 "primaryIdentifier": ["/properties/Arn"]}`

// service is one resource type, with a provider and a stand-in for AWS.
type service struct {
	t  *testing.T
	s  *Server
	rt *cloudformation.BuiltResource
	*standin.Controlled
	went []string // the path of each request
}

func newService(t *testing.T, schema string) *service {
	t.Helper()
	rs, err := cloudformation.ParseResourceSchema([]byte(schema))
	if err != nil {
		t.Fatal(err)
	}
	built, _, err := cloudformation.Build(map[string]*cloudformation.ResourceSchema{rs.TypeName: rs})
	if err != nil {
		t.Fatal(err)
	}
	aws, err := standin.NewCloudControl([]byte(`{"` + rs.TypeName + `": ` + schema + `}`))
	if err != nil {
		t.Fatal(err)
	}
	x := &service{t: t, Controlled: aws.Type(rs.TypeName)}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		x.went = append(x.went, strings.Trim(r.URL.Path, "/"))
		r.URL.Path = "/"
		aws.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	x.s = New("aws", built, ccapi.NewClient(srv.URL, nil))
	x.s.PollInterval = time.Millisecond
	for _, x.rt = range built {
		return x
	}
	t.Fatal("nothing was built")
	return nil
}

type object map[string]any

func (x *service) value(v object) *tfprotov6.DynamicValue {
	x.t.Helper()
	val := tftypes.NewValue(x.rt.ObjectType, nil)
	if v != nil {
		var plain any
		raw, _ := json.Marshal(v)
		_ = json.Unmarshal(raw, &plain)
		var err error
		if val, err = wire.FromJSON(plain, x.rt.ObjectType); err != nil {
			x.t.Fatal(err)
		}
	}
	dv, err := tfprotov6.NewDynamicValue(x.rt.ObjectType, val)
	if err != nil {
		x.t.Fatal(err)
	}
	return &dv
}

func (x *service) plain(dv *tfprotov6.DynamicValue) object {
	x.t.Helper()
	val, err := dv.Unmarshal(x.rt.ObjectType)
	if err != nil {
		x.t.Fatal(err)
	}
	v, err := wire.ToJSON(val)
	if err != nil {
		x.t.Fatal(err)
	}
	return v.(map[string]any)
}

// apply creates or changes, and says what the provider says if it refuses.
func (x *service) apply(prior, planned object) (object, string) {
	x.t.Helper()
	had := len(x.Log())
	res, err := x.s.ApplyResourceChange(context.Background(), &tfprotov6.ApplyResourceChangeRequest{
		TypeName: x.rt.ResourceTypeName, PriorState: x.value(prior), PlannedState: x.value(planned)})
	if err != nil {
		x.t.Fatal(err)
	}
	writes := 0
	for _, e := range x.Log()[had:] {
		if e.Writes() {
			writes++
		}
	}
	if marked := string(res.Private) == unsent.Mark; marked != (writes == 0 && len(res.Diagnostics) > 0) {
		x.t.Errorf("%d requests, %d errors, and Private is %q", writes, len(res.Diagnostics), res.Private)
	}
	if len(res.Diagnostics) > 0 {
		return nil, res.Diagnostics[0].Summary + ": " + res.Diagnostics[0].Detail
	}
	return x.plain(res.NewState), ""
}

// must is apply for what has to work.
func (x *service) must(prior, planned object) object {
	x.t.Helper()
	state, refused := x.apply(prior, planned)
	if refused != "" {
		x.t.Fatal(refused)
	}
	return state
}

// sent is the desired state or the patch in the last request for the action.
func (x *service) sent(action string) string {
	log := x.Log()
	for i := len(log) - 1; i >= 0; i-- {
		if strings.HasSuffix(log[i].Path, action) {
			var body map[string]string
			_ = json.Unmarshal([]byte(log[i].Body), &body)
			return body["DesiredState"] + body["PatchDocument"]
		}
	}
	return ""
}

func (x *service) wasSent(action, want string) {
	x.t.Helper()
	if got := x.sent(action); got != want {
		x.t.Errorf("%s sent\n%s, want\n%s", action, got, want)
	}
}

func equal(t *testing.T, what string, got, want any) {
	t.Helper()
	g, _ := json.Marshal(got)
	w, _ := json.Marshal(want)
	if string(g) != string(w) {
		t.Errorf("%s is %s, want %s", what, g, w)
	}
}

// with is a state with some attributes changed.
func (state object) with(changes object) object {
	out := maps.Clone(state)
	maps.Copy(out, changes)
	return out
}

func TestNamesInside(t *testing.T) {
	x := newService(t, serviceSchema)
	tags := []any{object{"key": "team", "value": "a"}}
	variables := object{"key": "x", "Some.Name": "y", "inner": object{"camelCase": true}}
	state := x.must(nil, object{"tags": tags, "variables": variables})
	x.wasSent("CreateResource", `{"Tags":[{"Key":"team","Value":"a"}],"Variables":{"Some.Name":"y","inner":{"camelCase":true},"key":"x"}}`)
	equal(t, "tags", state["tags"], tags)
	equal(t, "variables", state["variables"], variables)
}

func TestNullsInsideAreNotSent(t *testing.T) {
	x := newService(t, serviceSchema)
	x.must(nil, object{
		"network":   object{"port": 80, "rules": []any{object{"from_port": 1}}},
		"source":    object{"s3_bucket": "b"},
		"variables": object{"mine": nil},
	})
	x.wasSent("CreateResource", `{"Network":{"Port":80,"Rules":[{"FromPort":1}]},"Source":{"S3Bucket":"b"},"Variables":{"mine":null}}`)
}

// A patch replaces a property as a whole, so what is taken out inside it is
// gone because the new value doesn't have it. At the top it takes a remove.
func TestTakingSomethingOut(t *testing.T) {
	x := newService(t, serviceSchema)
	state := x.must(nil, object{
		"network": object{"port": 80, "subnet_ids": []any{"a"}, "rules": []any{object{"from_port": 1, "to_port": 2}}},
		"tags":    []any{object{"key": "team", "value": "a"}},
	})

	inside := x.must(state, state.with(object{
		"network": object{"port": 80, "subnet_ids": nil, "rules": []any{object{"from_port": 1, "to_port": nil}}}}))
	x.wasSent("UpdateResource", `[{"op":"replace","path":"/Network","value":{"Port":80,"Rules":[{"FromPort":1}]}}]`)
	equal(t, "network", inside["network"], object{"port": 80, "host_name": "example", "zone": nil, "subnet_ids": nil,
		"rules": []any{object{"from_port": 1, "to_port": nil, "hosts": nil, "rule_id": "example"}}})

	top := x.must(inside, inside.with(object{"tags": nil}))
	x.wasSent("UpdateResource", `[{"op":"remove","path":"/Tags"}]`)
	equal(t, "tags", top["tags"], nil)
}

// Only the property itself is AWS's, or fixed. The rest of its object is sent,
// in a create and in a change.
func TestReadOnlyAndFixedInside(t *testing.T) {
	x := newService(t, serviceSchema)
	state := x.must(nil, object{"arn": "mine", "network": object{"port": 80, "zone": "z", "host_name": "mine",
		"rules": []any{object{"from_port": 1, "rule_id": "mine"}}}})
	x.wasSent("CreateResource", `{"Network":{"Port":80,"Rules":[{"FromPort":1}],"Zone":"z"}}`)
	network := object(state["network"].(map[string]any))
	equal(t, "host_name", network["host_name"], "example")

	state = x.must(state, state.with(object{"network": network.with(object{"port": 81})}))
	x.wasSent("UpdateResource", `[{"op":"replace","path":"/Network","value":{"Port":81,"Rules":[{"FromPort":1}],"Zone":"z"}}]`)
	equal(t, "network", state["network"], network.with(object{"port": 81}))
}

// asked is how many requests AWS got.
func (x *service) asked() int { return len(x.Log()) }

// replaces is what a plan says that it takes a new resource for.
func (x *service) replaces(prior, proposed object) string {
	x.t.Helper()
	res, err := x.s.PlanResourceChange(context.Background(), &tfprotov6.PlanResourceChangeRequest{
		TypeName: x.rt.ResourceTypeName, PriorState: x.value(prior), ProposedNewState: x.value(proposed)})
	if err != nil {
		x.t.Fatal(err)
	}
	if len(res.Diagnostics) > 0 {
		x.t.Fatal(res.Diagnostics[0].Detail)
	}
	var out []string
	for _, p := range res.RequiresReplace {
		var names []string
		for _, s := range p.Steps() {
			names = append(names, string(s.(tftypes.AttributeName)))
		}
		out = append(out, strings.Join(names, "."))
	}
	return strings.Join(out, " ")
}

func TestAChangeOfWhatIsFixedIsRefused(t *testing.T) {
	x := newService(t, serviceSchema)
	rule := func(from, to int) object { return object{"from_port": from, "to_port": to} }
	state := x.must(nil, object{"name": "n", "network": object{"port": 80, "zone": "z", "rules": []any{rule(1, 1), rule(2, 2)}}})
	network := object(state["network"].(map[string]any))
	rules := func(r ...any) object { return state.with(object{"network": network.with(object{"rules": r})}) }

	for _, c := range []struct {
		what    string
		planned object
		fixed   string // empty if AWS can do it
	}{
		{"the name", state.with(object{"name": "m"}), "name"},
		{"the name and a tag", state.with(object{"name": "m", "tags": []any{object{"key": "a", "value": "b"}}}), "name"},
		{"no name", state.with(object{"name": nil}), "name"},
		{"inside an object", state.with(object{"network": network.with(object{"zone": "y", "port": 81})}), "network.zone"},
		{"two at once", state.with(object{"name": "m", "network": network.with(object{"zone": nil})}), "name network.zone"},
		{"no object any more", state.with(object{"network": nil}), "network.zone"},
		{"inside a list", rules(rule(1, 1), rule(3, 2)), "network.rules"},
		{"a port in the list that isn't fixed", rules(rule(1, 5), rule(2, 2)), ""},
		{"a list in the list", rules(rule(1, 1).with(object{"hosts": []any{"h"}}), rule(2, 2)), ""},
		{"one rule more", rules(rule(1, 1), rule(2, 2), rule(3, 3)), ""},
		{"no port in the list that isn't fixed", rules(rule(1, 1), object{"from_port": 2}), ""},
		{"the rules the other way round", rules(rule(2, 2), rule(1, 1)), ""},
		{"one rule less", rules(rule(2, 2)), ""},
	} {
		if got := x.replaces(state, c.planned); got != c.fixed {
			t.Errorf("%s: a plan says that %q takes a new resource, want %q", c.what, got, c.fixed)
		}
		if c.fixed == "" {
			continue
		}
		before := x.asked()
		got, refused := x.apply(state, c.planned)
		want := "AWS takes " + strings.ReplaceAll(c.fixed, " ", ", ") + " only in the create of AWS::Test::Service. This change takes a destroy and a create. Nothing was sent."
		if got != nil || !strings.HasSuffix(refused, want) {
			t.Errorf("%s: got %v and %q, want %q", c.what, got, refused, want)
		}
		if x.asked() != before {
			t.Errorf("%s: something was sent", c.what)
		}
	}

	if got := x.replaces(nil, state) + x.replaces(state, nil); got != "" {
		t.Errorf("a create or a destroy takes a new resource for %s", got)
	}
	x.must(state, rules(rule(1, 5), rule(2, 2)))
	x.wasSent("UpdateResource", `[{"op":"replace","path":"/Network","value":{"Port":80,"Rules":[{"FromPort":1,"ToPort":5},{"FromPort":2,"ToPort":2}],"Zone":"z"}}]`)
}

// A change that leaves nothing to send isn't done.
func TestNothingToSendIsNotDone(t *testing.T) {
	x := newService(t, serviceSchema)
	state := x.must(nil, object{"tags": []any{object{"key": "a", "value": "b"}}})
	before := x.asked()

	if _, refused := x.apply(state, state.with(object{"arn": "other"})); !strings.Contains(refused, "Only AWS sets what is changed in arn. Nothing was sent.") {
		t.Errorf("a change of the ARN: %q", refused)
	}
	equal(t, "the state after no change", x.must(state, state), state)

	// ubx leaves out what it takes away, and an attribute that AWS can fill in
	// arrives as unknown then.
	attrs := map[string]tftypes.Value{}
	planned, err := x.value(state).Unmarshal(x.rt.ObjectType)
	if err != nil {
		t.Fatal(err)
	}
	if err := planned.As(&attrs); err != nil {
		t.Fatal(err)
	}
	attrs["tags"] = tftypes.NewValue(attrs["tags"].Type(), tftypes.UnknownValue)
	dv, err := tfprotov6.NewDynamicValue(x.rt.ObjectType, tftypes.NewValue(x.rt.ObjectType, attrs))
	if err != nil {
		t.Fatal(err)
	}
	res, err := x.s.ApplyResourceChange(context.Background(), &tfprotov6.ApplyResourceChangeRequest{
		TypeName: x.rt.ResourceTypeName, PriorState: x.value(state), PlannedState: &dv})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Diagnostics) == 0 || !strings.Contains(res.Diagnostics[0].Detail, "There is no value for tags. A null takes it out. Nothing was sent.") {
		t.Errorf("tags without a value: %+v", res)
	}
	if x.asked() != before {
		t.Error("something was sent")
	}
}

// TestIdentifierInside is a resource that AWS knows by something inside an
// object, as AWS::QuickSight::RefreshSchedule by Schedule.ScheduleId.
func TestIdentifierInside(t *testing.T) {
	x := newService(t, `{"typeName": "AWS::Test::Schedule",
 "handlers": {"create": {}, "read": {}, "update": {}, "delete": {}, "list": {}},
 "properties": {
  "Account": {"type": "string"},
  "Schedule": {"type": "object", "properties": {"ScheduleId": {"type": "string"}, "Group": {"type": "string"}, "Hour": {"type": "integer"}}}},
 "createOnlyProperties": ["/properties/Account", "/properties/Schedule/ScheduleId", "/properties/Schedule/Group"],
 "primaryIdentifier": ["/properties/Account", "/properties/Schedule/Group", "/properties/Schedule/ScheduleId"]}`)
	equal(t, "what ubx looks it up by", x.rt.IdentityAttrs(), []string{"account", "schedule", "aws_region"})

	state := x.must(nil, object{"account": "a", "schedule": object{"schedule_id": "s", "group": "g", "hour": 1}})
	state = x.must(state, state.with(object{"schedule": object{"schedule_id": "s", "group": "g", "hour": 2}}))
	equal(t, "the state", state, object{"account": "a", "aws_region": nil, "schedule": object{"schedule_id": "s", "group": "g", "hour": 2}})

	_, wrong := x.apply(object{"account": "a", "schedule": object{"hour": 2}}, state)
	if !strings.Contains(wrong, `"schedule.group" is not set`) {
		t.Errorf("without a part of the identifier it says %q", wrong)
	}
	if log := x.Log(); !strings.Contains(log[len(log)-1].Body, `"Identifier":"a|g|s"`) {
		t.Errorf("the last request is %s", log[len(log)-1].Body)
	}
}
