package server

import (
	"context"
	"encoding/json"
	"maps"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/ubiquex/ubx-provider-dynamic/internal/cloudformation"
	"github.com/ubiquex/ubx-provider-dynamic/internal/cloudformation/ccapi"
	"github.com/ubiquex/ubx-provider-dynamic/internal/smithy"
	"github.com/ubiquex/ubx-provider-dynamic/internal/standin"
	"github.com/ubiquex/ubx-provider-dynamic/internal/wire"
)

// These tests are about what is inside a property: lists, maps and objects.
// What the provider sends goes to the strict stand-in for Cloud Control.

const serviceSchema = `{"typeName": "AWS::Test::Service",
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
  "Rule": {"type": "object", "properties": {"FromPort": {"type": "integer"}, "ToPort": {"type": "integer"}, "RuleId": {"type": "string"}}}},
 "readOnlyProperties": ["/properties/Arn", "/properties/Network/HostName", "/properties/Network/Rules/*/RuleId"],
 "createOnlyProperties": ["/properties/Name", "/properties/Network/Zone", "/properties/Network/Rules/*/FromPort"],
 "primaryIdentifier": ["/properties/Arn"]}`

// service is one resource type, with a provider and a stand-in for AWS.
type service struct {
	t  *testing.T
	s  *Server
	rt *cloudformation.BuiltResource
	*standin.Controlled
}

func newService(t *testing.T, schema string) *service {
	t.Helper()
	rs, err := cloudformation.ParseResourceSchema([]byte(schema))
	if err != nil {
		t.Fatal(err)
	}
	built, _, err := cloudformation.Build(map[string]*cloudformation.ResourceSchema{rs.TypeName: rs}, smithy.KnownNames{})
	if err != nil {
		t.Fatal(err)
	}
	aws, err := standin.NewCloudControl([]byte(`{"` + rs.TypeName + `": ` + schema + `}`))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(aws)
	t.Cleanup(srv.Close)
	s := New("aws", built, ccapi.NewClient(srv.URL, nil))
	s.PollInterval = time.Millisecond
	for _, rt := range built {
		return &service{t, s, rt, aws.Type(rs.TypeName)}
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
	res, err := x.s.ApplyResourceChange(context.Background(), &tfprotov6.ApplyResourceChangeRequest{
		TypeName: x.rt.ResourceTypeName, PriorState: x.value(prior), PlannedState: x.value(planned)})
	if err != nil {
		x.t.Fatal(err)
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
		"rules": []any{object{"from_port": 1, "to_port": nil, "rule_id": "example"}}})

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
