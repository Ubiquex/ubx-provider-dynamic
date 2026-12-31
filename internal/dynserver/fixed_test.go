package dynserver

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
)

// Like a database server of Azure. All values are made up.
const server = `"location": {"type": "string", "x-ms-mutability": ["read", "create"]}, "size": {"type": "string"}, "properties": {"type": "object", "properties": {
  "login": {"type": "string", "x-ms-mutability": ["read", "create"]},
  "password": {"type": "string", "x-ms-secret": true, "x-ms-mutability": ["create", "update"]},
  "restoreFrom": {"type": "string", "x-ms-mutability": ["create"]},
  "key": {"type": "string", "writeOnly": true},
  "version": {"type": "string"}}}`

func serverState() object {
	return object{"thing": "a", "location": "x", "size": "s", "properties": object{"login": "l", "password": "made-up-1", "restore_from": "r", "key": "made-up-2", "version": "1"}}
}

func (x *api) plans(prior, planned object) *tfprotov6.PlanResourceChangeRequest {
	return &tfprotov6.PlanResourceChangeRequest{TypeName: x.rt.TypeName, PriorState: x.value(prior), ProposedNewState: x.value(planned)}
}

// replaces is what a plan says can't change without a destroy and a create.
func (x *api) replaces(prior, planned object) string {
	x.t.Helper()
	res, err := x.s.PlanResourceChange(context.Background(), x.plans(prior, planned))
	if err != nil {
		x.t.Fatal(err)
	}
	if len(res.Diagnostics) > 0 {
		x.t.Fatal(res.Diagnostics[0].Detail)
	}
	var out []string
	for _, p := range res.RequiresReplace {
		out = append(out, strings.ReplaceAll(strings.ReplaceAll(p.String(), `AttributeName("`, ""), `")`, ""))
	}
	return strings.Join(out, " ")
}

func TestWhatIsFixedIsRefused(t *testing.T) {
	x := newAPI(t, one(thing(server), thing(server), thing(server)))
	for _, c := range []struct {
		what  string
		next  object
		fixed string
		says  string
	}{
		{"at the top", x.with(serverState(), object{"location": "y"}), "location", "takes location only in the create"},
		{"inside an object", inside(x, serverState(), object{"login": "m"}), "properties.login", "takes properties.login only in the create"},
		{"with something else", x.with(inside(x, serverState(), object{"login": "m"}), object{"size": "m"}), "properties.login", "Nothing was sent"},
		{"what is never shown", inside(x, serverState(), object{"restore_from": "q"}), "properties.restore_from", "Nothing was sent"},
		{"taken out", x.with(serverState(), object{"location": nil}), "location", "write the value that it has"},
		{"the path", x.with(serverState(), object{"thing": "b"}), "thing", "takes thing only in the create"},
	} {
		x.answers(200, `{}`)
		if got := x.replaces(serverState(), c.next); got != c.fixed {
			t.Errorf("%s: the plan says %q is fixed, want %q", c.what, got, c.fixed)
		}
		if _, refused := x.apply(serverState(), c.next); !strings.Contains(refused, c.says) {
			t.Errorf("%s: the change says %q, want %q in it", c.what, refused, c.says)
		}
		x.was()
	}
	if got := x.replaces(nil, serverState()) + x.replaces(serverState(), nil) + x.replaces(serverState(), inside(x, serverState(), object{"version": "2", "password": "made-up-3"})); got != "" {
		t.Errorf("%q is said to be fixed", got)
	}
}

// Without an operation to change it, all of a type is fixed.
func TestWithoutAnUpdateAllOfItIsFixed(t *testing.T) {
	ok := `"responses": {"200": {"description": "ok", "content": {"application/json": {"schema": {"$ref": "#/components/schemas/thing"}}}}}`
	x := newAPI(t, `{"openapi": "3.0.0", "info": {"title": "t", "version": "1"}, "paths": {
	 "/things": {"post": {"requestBody": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/thing"}}}}, `+strings.Replace(ok, "200", "201", 1)+`}},
	 "/things/{id}": {"parameters": [{"name": "id", "in": "path", "required": true, "schema": {"type": "string"}}], "get": {`+ok+`}, "delete": {"responses": {"204": {"description": "ok"}}}}},
	 "components": {"schemas": {"thing": {"type": "object", "properties": {"id": {"type": "string", "readOnly": true}, "size": {"type": "string"}, "inner": {"type": "object", "properties": {"note": {"type": "string"}}}}}}}}`)
	has := object{"id": "1", "size": "s", "inner": object{"note": "n"}}
	next := object{"id": "1", "size": "m", "inner": object{"note": "o"}}
	if got := x.replaces(has, next); got != "inner size" {
		t.Errorf("the plan says %q is fixed", got)
	}
	x.answers(200, `{}`)
	if _, refused := x.apply(has, next); !strings.Contains(refused, "There is no update operation. The API takes inner, size only in the create") {
		t.Errorf("the change says %q", refused)
	}
	x.was()
	equal(t, "the state without a change", x.must(has, has), has)
}

// The state keeps what the API never shows, and a mask is not the value.
func TestWhatIsNeverShownMakesNoDifference(t *testing.T) {
	x := newAPI(t, one(thing(server), "", thing(server)))
	x.answers(200, `{"location": "x", "size": "s", "properties": {"login": "l", "version": "1"}}`)
	state := x.must(nil, serverState())
	equal(t, "the state after the create", state, serverState())
	for _, mask := range []string{`null`, `""`, `"****"`, `{}`} {
		x.answers(200, fmt.Sprintf(`{"location": "x", "size": "s", "properties": {"login": "l", "version": "1", "password": %s, "key": %s, "restoreFrom": %s}}`, mask, mask, mask))
		equal(t, "a read with "+mask+" for a secret", x.read(state), serverState())
	}
	if got := x.replaces(state, serverState()); got != "" {
		t.Errorf("the same program is a change of %s", got)
	}

	// A PUT says all of it, and one of a new secret says that.
	x.answers(200, `{"location": "x", "size": "m", "properties": {"login": "l", "version": "1", "password": "****"}}`)
	state = x.must(state, x.with(state, object{"size": "m"}))
	x.was(request{"PUT", "/things/a", `{"location": "x", "size": "m", "properties": {"login": "l", "password": "made-up-1", "key": "made-up-2", "restoreFrom": "r", "version": "1"}}`})
	state = x.must(state, inside(x, state, object{"password": "made-up-3"}))
	if got := state["properties"].(object)["password"]; got != "made-up-3" {
		t.Errorf("the state has %v after a change of the password", got)
	}

	// Taking one out is a wish that nobody could check.
	x.answers(200, `{}`)
	if _, refused := x.apply(state, inside(x, state, object{"key": nil})); !strings.Contains(refused, "say what becomes of properties.key") {
		t.Errorf("the change says %q", refused)
	}
	x.was()
}

// A PATCH has a secret in it only if it is a new one.
func TestAPatchDoesNotRepeatASecret(t *testing.T) {
	x := newAPI(t, one(thing(server), thing(server), thing(server)))
	x.answers(200, `{"location": "x", "size": "m", "properties": {"login": "l", "version": "2"}}`)
	state := x.must(serverState(), x.with(inside(x, serverState(), object{"version": "2"}), object{"size": "m"}))
	x.was(request{"PATCH", "/things/a", `{"size": "m", "properties": {"version": "2"}}`})
	equal(t, "the state", state, x.with(inside(x, serverState(), object{"version": "2"}), object{"size": "m"}))
	x.answers(200, `{}`).must(serverState(), inside(x, serverState(), object{"password": "made-up-3"}))
	x.was(request{"PATCH", "/things/a", `{"properties": {"password": "made-up-3"}}`})
}

// Kubernetes says in no schema what is immutable. The user has to see what the
// API says, to the end.
func TestTheErrorOfTheAPIReachesTheUser(t *testing.T) {
	x := newAPI(t, one(thing(vm), thing(vm), thing(vm)))
	text := `Deployment.apps \"a\" is invalid: spec.selector: Invalid value: ` + strings.Repeat("x", 2000) + `: field is immutable`
	x.answers(422, `{"kind": "Status", "status": "Failure", "message": "`+text+`", "reason": "Invalid", "code": 422}`)
	if _, refused := x.apply(vmState(), x.with(vmState(), object{"location": "z"})); !strings.Contains(refused, text) || !strings.Contains(refused, `"reason": "Invalid"`) {
		t.Errorf("the change says %q", refused)
	}
}

// The mark can be in the request alone.
func TestARequestSaysWhatIsHidden(t *testing.T) {
	x := newAPI(t, one(thing(`"key": {"type": "string", "x-ms-secret": true}, "size": {"type": "string"}`), "", thing(`"key": {"type": "string"}, "size": {"type": "string"}`)))
	x.answers(200, `{"size": "s", "key": "****"}`)
	equal(t, "the state", x.must(nil, object{"thing": "a", "key": "made-up", "size": "s"}), object{"thing": "a", "key": "made-up", "size": "s"})
}

// A spec can say in the answer alone that something is never shown: it isn't
// there. If the API shows it all the same, that is what it has.
func TestWhatTheAnswerDoesNotHaveIsKept(t *testing.T) {
	takes := thing(`"size": {"type": "string"}, "properties": ` + thing(`"password": {"type": "string"}, "version": {"type": "string"}`) + `, "free": ` + thing(`"note": {"type": "string"}`))
	x := newAPI(t, one(takes, "", thing(`"size": {"type": "string"}, "properties": `+thing(`"version": {"type": "string"}`)+`, "free": {"type": "object"}`)))
	made := object{"thing": "a", "size": "s", "properties": object{"password": "made-up", "version": "1"}, "free": object{"note": "n"}}
	x.answers(200, `{"size": "s", "properties": {"version": "1"}, "free": {"note": "n"}}`)
	state := x.must(nil, made)
	equal(t, "the state", state, made)
	equal(t, "a read", x.read(state), made)
	x.answers(200, `{"size": "s", "properties": {"version": "1", "password": "new"}, "free": {}}`)
	equal(t, "a read that shows it", x.read(state), object{"thing": "a", "size": "s", "properties": object{"password": "new", "version": "1"}, "free": object{}})

	// An answer with nothing of the request has the thing somewhere else in it.
	x = newAPI(t, one(takes, "", thing(`"result": {"type": "object"}`)))
	x.answers(200, `{"result": {}}`)
	if state := x.must(nil, object{"thing": "a", "size": "s"}); state["size"] != nil {
		t.Errorf("the state has the size %v, and no answer had one", state["size"])
	}
}

// A repository is made in an organization and read by its owner. Nothing shows
// the organization, so after an import the state doesn't have it.
func TestWhatOnlyThePathOfTheCreateSays(t *testing.T) {
	body := thing(`"name": {"type": "string"}, "note": {"type": "string"}, "owner": {"type": "string", "readOnly": true}`)
	ok := func(code string) string {
		return `"responses": {"` + code + `": {"description": "ok", "content": {"application/json": {"schema": {"$ref": "#/components/schemas/repo"}}}}}`
	}
	x := newAPI(t, `{"openapi": "3.0.0", "info": {"title": "t", "version": "1"}, "paths": {
	 "/orgs/{org}/repos": {"parameters": [{"name": "org", "in": "path", "required": true, "schema": {"type": "string"}}],
	  "post": {"requestBody": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/repo"}}}}, `+ok("201")+`}},
	 "/repos/{owner}/{repo}": {"parameters": [{"name": "owner", "in": "path", "required": true, "schema": {"type": "string"}}, {"name": "repo", "in": "path", "required": true, "schema": {"type": "string"}}],
	  "get": {`+ok("200")+`}, "patch": {"requestBody": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/repo"}}}}, `+ok("200")+`}, "delete": {"responses": {"204": {"description": "ok"}}}}}, "components": {"schemas": {"repo": `+body+`}}}`)
	x.answers(200, `{"name": "r", "note": "m", "owner": "o"}`)
	has := object{"owner": "o", "name": "r", "note": "n"}
	state := x.must(has, x.with(has, object{"org": "o", "note": "m"}))
	x.was(request{"PATCH", "/repos/o/r", `{"note": "m"}`})
	equal(t, "the state", state, object{"owner": "o", "org": "o", "name": "r", "note": "m"})
	x.answers(200, `{}`)
	equal(t, "the organization alone", x.must(has, x.with(has, object{"org": "o"})), x.with(has, object{"org": "o"}))
	if got := x.replaces(has, x.with(has, object{"org": "o"})); got != "" {
		t.Errorf("the plan says that %s is fixed", got)
	}
	if _, refused := x.apply(state, x.with(state, object{"org": "p"})); !strings.Contains(refused, "takes org only in the create") {
		t.Errorf("the change says %q", refused)
	}
	x.was()
}
