package server

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
)

// The schemas in ../testdata/registry are from the registry of AWS, as they
// were on 2026-12-30. The passwords are made up.

func fromRegistry(t *testing.T, name string) *service {
	t.Helper()
	raw, err := os.ReadFile("../testdata/registry/aws-" + name + ".json")
	if err != nil {
		t.Fatal(err)
	}
	return newService(t, string(raw))
}

func (x *service) read(current object) object {
	x.t.Helper()
	res, err := x.s.ReadResource(context.Background(), &tfprotov6.ReadResourceRequest{TypeName: x.rt.ResourceTypeName, CurrentState: x.value(current)})
	if err != nil {
		x.t.Fatal(err)
	}
	if len(res.Diagnostics) > 0 {
		x.t.Fatal(res.Diagnostics[0].Detail)
	}
	return x.plain(res.NewState)
}

// plan is what the provider makes of a program: what it doesn't say is null.
func (x *service) plan(prior, program object) object {
	x.t.Helper()
	res, err := x.s.PlanResourceChange(context.Background(), &tfprotov6.PlanResourceChangeRequest{
		TypeName: x.rt.ResourceTypeName, PriorState: x.value(prior), ProposedNewState: x.value(prior.with(program)), Config: x.value(program)})
	if err != nil {
		x.t.Fatal(err)
	}
	if len(res.Diagnostics) > 0 {
		x.t.Fatal(res.Diagnostics[0].Detail)
	}
	return x.plain(res.PlannedState)
}

// updates is how many changes were sent.
func (x *service) updates() int {
	n := 0
	for _, e := range x.Log() {
		if strings.HasSuffix(e.Path, "UpdateResource") {
			n++
		}
	}
	return n
}

// A password that is fixed at creation stays in the program. That isn't a
// change of it.
func TestAFixedPasswordIsNoChange(t *testing.T) {
	x := fromRegistry(t, "directoryservice-simplead")
	program := object{"name": "corp.example.com", "size": "Small", "password": "made-up-1",
		"vpc_settings": object{"vpc_id": "vpc-1", "subnet_ids": []any{"subnet-1", "subnet-2"}}}
	state := x.must(nil, program)
	equal(t, "the password after the create", state["password"], "made-up-1")
	seen, _ := x.Seen()
	if _, shown := seen.(map[string]any)["Password"]; shown {
		t.Fatal("the stand-in shows the password")
	}
	state = x.read(state)
	equal(t, "the password after a read", state["password"], "made-up-1")
	equal(t, "a second read", x.read(state), state)
	equal(t, "the plan with the same program", x.plan(state, program), state)

	state = x.must(state, state.with(object{"enable_sso": false}))
	x.wasSent("UpdateResource", `[{"op":"replace","path":"/EnableSso","value":false}]`)
	equal(t, "the password after a change of something else", state["password"], "made-up-1")

	if _, refused := x.apply(state, state.with(object{"password": "made-up-2"})); !strings.Contains(refused, "takes password only in the create") || strings.Contains(refused, "never shows") {
		t.Errorf("another password: %q", refused)
	}

	// Imported, or made with an older version: the state has no password.
	res, err := x.s.ImportResourceState(context.Background(), &tfprotov6.ImportResourceStateRequest{TypeName: x.rt.ResourceTypeName, ID: state["directory_id"].(string)})
	if err != nil || len(res.Diagnostics) > 0 {
		t.Fatal(err, res.Diagnostics)
	}
	imported := x.plain(res.ImportedResources[0].State)
	equal(t, "the password after an import", imported["password"], nil)
	if _, refused := x.apply(imported, imported.with(object{"password": "made-up-1"})); !strings.Contains(refused, "AWS never shows password, and the state has no value for it") || strings.Contains(refused, "made-up") {
		t.Errorf("a password for one that was imported: %q", refused)
	}
	if n := x.updates(); n != 1 {
		t.Errorf("%d changes were sent, want 1", n)
	}
}

// A password that can be changed is sent again only if it was.
func TestAnOpenPasswordIsSentIfItChanged(t *testing.T) {
	x := fromRegistry(t, "backupgateway-hypervisor")
	program := object{"host": "192.0.2.1", "username": "admin", "password": "made-up-1", "kms_key_arn": "alias/" + strings.Repeat("k", 50)}
	state := x.read(x.must(nil, program))
	equal(t, "the password after a read", state["password"], "made-up-1")
	equal(t, "the plan with the same program", x.plan(state, program), state)

	state = x.read(x.must(state, state.with(object{"host": "192.0.2.2"})))
	x.wasSent("UpdateResource", `[{"op":"replace","path":"/Host","value":"192.0.2.2"}]`)
	equal(t, "the password after a change of something else", state["password"], "made-up-1")

	state = x.read(x.must(state, state.with(object{"password": "made-up-2"})))
	x.wasSent("UpdateResource", `[{"op":"add","path":"/Password","value":"made-up-2"}]`)
	equal(t, "the password after it was changed", state["password"], "made-up-2")

	before := x.updates()
	if _, refused := x.apply(state, state.with(object{"password": nil})); !strings.HasPrefix(refused, "can't be taken out: AWS never shows password") {
		t.Errorf("without the password: %q", refused)
	}
	if x.updates() != before {
		t.Error("a password was taken out, and that was sent")
	}

	// AWS never says that the password was changed elsewhere. The state of
	// what it does show isn't touched by that.
	state["host"] = "192.0.2.9"
	equal(t, "the host after a read", x.read(state)["host"], "192.0.2.2")
}

// A password inside an object goes along when something else in the object
// changes: AWS gets the whole object, and one without the password is one that
// it was taken out of.
func TestAPasswordInside(t *testing.T) {
	x := fromRegistry(t, "appstream-directoryconfig")
	account := func(name, password string) object {
		return object{"service_account_credentials": object{"account_name": name, "account_password": password}}
	}
	program := account("one", "made-up-1").with(object{"directory_name": "corp.example.com", "organizational_unit_distinguished_names": []any{"OU=a"}})
	state := x.read(x.must(nil, program))
	equal(t, "the account after a read", state["service_account_credentials"], account("one", "made-up-1")["service_account_credentials"])
	equal(t, "the plan with the same program", x.plan(state, program), state)

	x.must(state, state.with(object{"organizational_unit_distinguished_names": []any{"OU=b"}}))
	x.wasSent("UpdateResource", `[{"op":"replace","path":"/OrganizationalUnitDistinguishedNames","value":["OU=b"]}]`)
	state = x.read(x.must(state, state.with(account("two", "made-up-1"))))
	x.wasSent("UpdateResource", `[{"op":"add","path":"/ServiceAccountCredentials","value":{"AccountName":"two","AccountPassword":"made-up-1"}}]`)
	state = x.read(x.must(state, state.with(account("two", "made-up-2"))))
	equal(t, "the account in the end", state["service_account_credentials"], account("two", "made-up-2")["service_account_credentials"])
}

// The elements of a list have hidden values too, and each one keeps its own.
func TestHiddenInAList(t *testing.T) {
	x := fromRegistry(t, "globalaccelerator-crossaccountattachment")
	one, two := object{"cidr": nil, "endpoint_id": "a", "region": "eu-west-1"}, object{"cidr": nil, "endpoint_id": "b", "region": "us-east-1"}
	state := x.read(x.must(nil, object{"name": "n", "resources": []any{one, two}}))
	equal(t, "the resources", state["resources"], []any{one, two})
	state = x.read(x.must(state, state.with(object{"resources": []any{two}})))
	equal(t, "the resources without the first", state["resources"], []any{two})
}

// For AWS a value that is fixed and never shown is a new one in every patch.
func TestFixedAndHiddenIsInNoPatch(t *testing.T) {
	x := newService(t, `{"typeName": "AWS::Test::Pipe",
 "handlers": {"create": {}, "read": {}, "update": {}, "delete": {}},
 "properties": {"Id": {"type": "string"},
  "Source": {"type": "object", "properties": {"Start": {"type": "string"}, "Size": {"type": "integer"}, "Shown": {"type": "string"}}}},
 "readOnlyProperties": ["/properties/Id"], "primaryIdentifier": ["/properties/Id"],
 "createOnlyProperties": ["/properties/Source/Start"],
 "writeOnlyProperties": ["/properties/Source/Start", "/properties/Source/Size"]}`)
	state := x.read(x.must(nil, object{"source": object{"start": "LATEST", "size": 1, "shown": "a"}}))
	want := object{"start": "LATEST", "size": 2, "shown": "a"}
	state = x.read(x.must(state, state.with(object{"source": want})))
	x.wasSent("UpdateResource", `[{"op":"add","path":"/Source","value":{"Shown":"a","Size":2}}]`)
	equal(t, "the source", state["source"], want)
}

// What a pipe reads from is never shown, and the queue of an ActiveMQ broker in it
// is required and fixed. So no change of that broker can be sent, and the plan
// says so before. Another source has nothing of the kind.
func TestAFixedPartOfSomethingHidden(t *testing.T) {
	x := newService(t, `{"typeName": "AWS::Test::Pipe",
 "handlers": {"create": {}, "read": {}, "update": {}, "delete": {}},
 "properties": {"Id": {"type": "string"}, "Name": {"type": "string"},
  "Source": {"type": "object", "properties": {
   "Broker": {"type": "object", "properties": {"Queue": {"type": "string"}, "Size": {"type": "integer"}}, "required": ["Queue"]},
   "Topic": {"type": "object", "properties": {"Size": {"type": "integer"}}}}}},
 "readOnlyProperties": ["/properties/Id"], "primaryIdentifier": ["/properties/Id"],
 "createOnlyProperties": ["/properties/Source/Broker/Queue"],
 "writeOnlyProperties": ["/properties/Source"]}`)
	broker := func(size int) object {
		return object{"source": object{"broker": object{"queue": "q", "size": size}, "topic": nil}}
	}
	state := x.read(x.must(nil, broker(1).with(object{"name": "a"})))
	if got := x.replaces(state, state.with(broker(2))); got != "source.broker.queue" {
		t.Errorf("the plan takes a new one for %q", got)
	}
	_, refused := x.apply(state, state.with(broker(2)))
	if want := "AWS never shows source of AWS::Test::Pipe and takes it only as a whole, and it takes source.broker.queue in it only in the create"; !strings.Contains(refused, want) {
		t.Errorf("a change of the broker: %q", refused)
	}
	if n := x.updates(); n != 0 {
		t.Errorf("%d changes were sent", n)
	}
	state = x.read(x.must(state, state.with(object{"name": "b"})))
	x.wasSent("UpdateResource", `[{"op":"replace","path":"/Name","value":"b"}]`)
	if got := x.replaces(state, state.with(object{"name": "c"})); got != "" {
		t.Errorf("the plan takes a new one for %q", got)
	}

	topic := func(size int) object {
		return object{"source": object{"broker": nil, "topic": object{"size": size}}}
	}
	state = x.read(x.must(nil, topic(1).with(object{"name": "a"})))
	x.must(state, state.with(topic(2)))
	x.wasSent("UpdateResource", `[{"op":"add","path":"/Source","value":{"Topic":{"Size":2}}}]`)
}

// What says which one it is, can't change, also where AWS doesn't list it as
// fixed.
func TestTheIdentifierIsFixed(t *testing.T) {
	x := newService(t, `{"typeName": "AWS::Test::Association",
 "handlers": {"create": {}, "read": {}, "update": {}, "delete": {}},
 "properties": {"Fleet": {"type": "string"}, "Size": {"type": "integer"}},
 "required": ["Fleet"], "primaryIdentifier": ["/properties/Fleet"]}`)
	state := x.read(x.must(nil, object{"fleet": "a", "size": 1}))
	if _, refused := x.apply(state, state.with(object{"fleet": "b"})); !strings.Contains(refused, "AWS takes fleet only in the create") {
		t.Errorf("a change: %q", refused)
	}
	x.must(state, state.with(object{"size": 2}))
}

// AWS has no update for this one, and doesn't say that its properties are
// fixed. A change is refused before anything is sent.
func TestNoUpdateMakesAllFixed(t *testing.T) {
	x := fromRegistry(t, "omics-configuration")
	state := x.read(x.must(nil, object{"name": "n", "run_configurations": object{}, "description": "a"}))
	if _, refused := x.apply(state, state.with(object{"description": "b"})); !strings.Contains(refused, "AWS takes description only in the create") {
		t.Errorf("a change: %q", refused)
	}
	if n := x.updates(); n != 0 {
		t.Errorf("%d changes were sent", n)
	}
}

func TestTheHintForATypeThatIsNotOffered(t *testing.T) {
	s := New("aws", nil, nil)
	res, err := s.ValidateResourceConfig(context.Background(), &tfprotov6.ValidateResourceConfigRequest{TypeName: "aws_sqs_queue_policy"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Diagnostics) != 1 || !strings.Contains(res.Diagnostics[0].Detail, "Use aws_sqs_queue_inline_policy") {
		t.Errorf("%+v", res.Diagnostics)
	}
}
