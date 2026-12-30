package dynserver

import (
	"strings"
	"testing"
)

const (
	hasRegion   = `"region": {"type": "string"}`
	showsRegion = `"region": {"type": "object", "properties": {"slug": {"type": "string"}, "name": {"type": "string"}}}`
)

// A droplet is created with the slug of a region, and the answer has the region
// itself. Each has an attribute.
func TestWhatAnAnswerHasInAnotherForm(t *testing.T) {
	x := newAPI(t, made("thing_id", "string", thing(hasRegion+`, `+hasSize), thing(hasID+`, `+showsRegion+`, `+hasSize), thing(hasID+`, `+showsRegion+`, `+hasSize)))
	const nyc = `{"id": "a7", "size": 1, "region": {"slug": "nyc3", "name": "New York 3"}}`
	state := x.answers(200, nyc).must(nil, object{"org": "mine", "region": "nyc3", "size": 1, "thing_id": "?", "id": "?", "region_shown": "?"})
	x.was(request{"POST", "/o/mine/things", `{"region": "nyc3", "size": 1}`})
	equal(t, "region", state["region"], "nyc3")
	equal(t, "region_shown", state["region_shown"], object{"slug": "nyc3", "name": "New York 3"})

	// Somebody writes the region another way, and it is the same one.
	state["region"] = "NYC3"
	equal(t, "region after a read", x.read(state)["region"], "NYC3")
	// It isn't the same one any more.
	x.answers(200, strings.ReplaceAll(nyc, "nyc3", "ams3"))
	equal(t, "region after somebody moved it", x.read(state)["region"], "ams3")
	// ubx takes over what is there.
	equal(t, "region of an adopted one", x.read(object{"org": "mine", "thing_id": "a7"})["region"], "ams3")

	// A change of something else doesn't send it again.
	x.answers(200, nyc)
	x.must(state, x.with(state, object{"size": 2}))
	x.was(request{"PATCH", "/o/mine/things/a7", `{"size": 2}`})
}

// The same for a list, and for something that the object doesn't have in it.
func TestWhatAnAnswerHasInAnotherFormInAList(t *testing.T) {
	const takes = `"roles": {"type": "array", "items": {"type": "string"}}, "kind": {"type": "string"}`
	const shows = `"roles": {"type": "array", "items": {"type": "object", "properties": {"id": {"type": "string"}, "title": {"type": "string"}}}}, "kind": {"type": "object", "properties": {"width": {"type": "integer"}}}`
	x := newAPI(t, made("thing_id", "string", thing(takes), thing(hasID+`, `+shows), thing(hasID+`, `+shows)))
	x.answers(200, `{"id": "a7", "roles": [{"id": "r1", "title": "One"}, {"id": "r2", "title": "Two"}], "kind": {"width": 3}}`)
	state := x.read(object{"org": "mine", "thing_id": "a7"})
	equal(t, "roles", state["roles"], []any{"r1", "r2"})
	equal(t, "kind", state["kind"], nil)
	state = x.read(object{"org": "mine", "thing_id": "a7", "kind": "wide"})
	equal(t, "kind that was sent", state["kind"], "wide")
}

// Cloudflare takes a list of filters and answers with a list.
func TestACreateThatTakesAList(t *testing.T) {
	of := func(s string) string { return `{"type": "array", "items": ` + s + `}` }
	item := thing(hasID + `, ` + hasSize)
	spec := strings.Replace(made("thing_id", "string", of(thing(hasSize)), thing(`"success": {"type": "boolean"}, "result": `+of(item)), thing(`"success": {"type": "boolean"}, "result": `+item)),
		`"patch": {"requestBody": {"content": {"application/json": {"schema": `+of(thing(hasSize)), `"patch": {"requestBody": {"content": {"application/json": {"schema": `+thing(hasSize), 1)
	x := newAPI(t, spec)
	planned := object{"org": "mine", "size": 1, "thing_id": "?", "id": "?"}
	state := x.answers(200, `{"success": true, "result": [{"id": "a7", "size": 1}]}`).must(nil, planned)
	x.was(request{"POST", "/o/mine/things", `[{"size": 1}]`})
	equal(t, "thing_id", state["thing_id"], "a7")

	x.answers(200, `{"success": true, "result": {"id": "a7", "size": 2}}`)
	state = x.must(state, x.with(state, object{"size": 2}))
	x.was(request{"PATCH", "/o/mine/things/a7", `{"size": 2}`})
	equal(t, "size", state["size"], 2)

	// Which of two is it?
	x.answers(200, `{"success": true, "result": [{"id": "a7", "size": 1}, {"id": "a8", "size": 1}]}`)
	if _, refused := x.apply(nil, planned); !strings.Contains(refused, "its ID isn't in the answer") {
		t.Errorf("with two in the answer the create says %q", refused)
	}
}

// Datadog has another data.type for a change than for a create, and each is the
// only one that is taken.
func TestAChangeHasItsOwnConstants(t *testing.T) {
	data := func(only string) string {
		return thing(`"data": {"type": "object", "required": ["type"], "properties": {"type": {"type": "string", "enum": ["` + only + `"]}, ` + hasSize + `}}`)
	}
	shown := thing(`"data": ` + thing(hasID+`, `+hasSize+`, "type": {"type": "string"}`))
	x := newAPI(t, strings.Replace(made("thing_id", "string", data("create"), shown, shown), `"patch": {"requestBody": {"content": {"application/json": {"schema": `+data("create"), `"patch": {"requestBody": {"content": {"application/json": {"schema": `+data("update"), 1))
	x.answers(200, `{"data": {"id": "a7", "type": "thing", "size": 1}}`)
	state := x.must(nil, object{"org": "mine", "thing_id": "?", "data": object{"type": "create", "size": 1}})
	x.answers(200, `{"data": {"id": "a7", "type": "thing", "size": 2}}`)
	x.must(state, x.with(state, object{"data": object{"id": "a7", "type": "thing", "size": 2}}))
	x.was(request{"PATCH", "/o/mine/things/a7", `{"data": {"type": "update", "size": 2}}`})

	x.answers(200, `{}`)
	if _, refused := x.apply(state, x.with(state, object{"data": object{"id": "a7", "type": "mine", "size": 1}})); refused == "" {
		t.Error("a type that the user made up is taken")
	}
	x.was()
}

// Azure wants the properties in every PUT, also if all of them are its own. If
// there is something that the user can set, an empty object would say something.
func TestAnObjectThatHasToBeThere(t *testing.T) {
	const tags = `"tags": {"type": "object", "additionalProperties": {"type": "string"}}`
	put := func(props string) string {
		return `{"type": "object", "required": ["properties"], "properties": {` + tags + `, "properties": ` + thing(props) + `}}`
	}
	for props, want := range map[string]string{
		`"state": {"type": "string", "readOnly": true}`: `{"tags": {"a": "b"}, "properties": {}}`,
		hasSize: `{"tags": {"a": "b"}}`,
	} {
		x := newAPI(t, one(put(props), "", put(props)))
		x.answers(200, `{"tags": {}}`).must(object{"thing": "a"}, object{"thing": "a", "tags": object{"a": "b"}})
		x.was(request{"PUT", "/things/a", want})
	}
}

// Cloudflare says of most deletes that they need a body, and not what is in it.
func TestABodyWithNothingInIt(t *testing.T) {
	spec := strings.Replace(made("thing_id", "string", thing(hasSize), thing(hasID), thing(hasID)), `"delete": {`, `"delete": {"requestBody": {"required": true, "content": {"application/json": {"schema": {}}}}, `, 1)
	x := newAPI(t, spec)
	x.answers(200, `{"id": "a7"}`)
	x.read(object{"org": "mine", "thing_id": "a7"})
	x.must(object{"org": "mine", "thing_id": "a7"}, nil)
	x.was(request{"GET", "/o/mine/things/a7", ""}, request{"DELETE", "/o/mine/things/a7", "{}"})
}

// A PATCH for SCIM takes a list of what to do. Nobody has one later, so there is
// no change.
func TestAChangeThatNeedsWhatNobodyHas(t *testing.T) {
	takes := thing(hasSize)
	for name, patch := range map[string]string{
		"something new":       `{"type": "object", "required": ["Operations"], "properties": {"Operations": {"type": "array", "items": {"type": "string"}}, ` + hasSize + `}}`,
		"another kind of one": `{"type": "object", "required": ["size"], "properties": {"size": {"type": "array", "items": {"type": "string"}}}}`,
	} {
		x := newAPI(t, strings.Replace(made("thing_id", "string", takes, thing(hasID+`, `+hasSize), thing(hasID+`, `+hasSize)), `"patch": {"requestBody": {"content": {"application/json": {"schema": `+takes, `"patch": {"requestBody": {"content": {"application/json": {"schema": `+patch, 1))
		if x.rt.ObjectType.AttributeTypes["operations"] != nil {
			t.Errorf("%s: there is an attribute for it", name)
		}
		x.answers(200, `{}`)
		if _, refused := x.apply(object{"org": "mine", "thing_id": "a7", "size": 1}, object{"org": "mine", "thing_id": "a7", "size": 2}); !strings.Contains(refused, "Nothing was sent") {
			t.Errorf("%s: the change says %q", name, refused)
		}
		x.was()
	}
}

// A create of GitHub's repositories is chosen by the owner.
func TestTheOwnerOfARepository(t *testing.T) {
	repo := thing(`"name": {"type": "string"}, "owner": ` + thing(`"login": {"type": "string"}`) + `, ` + hasSize)
	ok := `"responses": {"200": {"description": "ok", "content": {"application/json": {"schema": {"$ref": "#/components/schemas/full-repository"}}}}}`
	body := func(more string) string {
		return `"requestBody": {"content": {"application/json": {"schema": {"type": "object", "required": ["name"], "properties": {"name": {"type": "string"}` + more + `}}}}}`
	}
	param := func(name string) string {
		return `{"name": "` + name + `", "in": "path", "required": true, "schema": {"type": "string"}}`
	}
	spec := `{"openapi": "3.0.0", "info": {"title": "t", "version": "1"}, "paths": {
	  "/user/repos": {"post": {"operationId": "repos/create-for-authenticated-user", ` + body(`, `+hasSize) + `, ` + ok + `}},
	  "/orgs/{org}/repos": {"post": {"parameters": [` + param("org") + `], "operationId": "repos/create-in-org", ` + body("") + `, ` + ok + `}},
	  "/repos/{owner}/{repo}": {"parameters": [` + param("owner") + `, ` + param("repo") + `], "get": {` + ok + `}, "delete": {"responses": {"204": {"description": "ok"}}}}},
	  "components": {"schemas": {"full-repository": ` + repo + `}}}`
	x := newAPI(t, spec)
	const isUser, isOrg, me = `{"login": "mona", "type": "User"}`, `{"login": "acme", "type": "Organization"}`, `{"login": "Mona"}`
	made := says{201, nil, `{"name": "r", "size": 1, "owner": {"login": "o"}}`}
	x.script(map[string][]says{"GET /users/acme": {{200, nil, isOrg}}})
	if _, refused := x.apply(nil, object{"name": "r", "owner_path": "acme", "repo": "s"}); !strings.Contains(refused, "repo and name are the same thing to the API, and here they are two. Nothing was sent") {
		t.Errorf("a create of r that is read at s says %q", refused)
	}
	for _, c := range []struct {
		does, owner string
		user, login says
		size        any
		post, says  string
	}{
		{"an organization", "acme", says{200, nil, isOrg}, says{}, nil, "POST /orgs/acme/repos", ""},
		{"the account of the login", "mona", says{200, nil, isUser}, says{200, nil, me}, 1, "POST /user/repos", ""},
		{"somebody else", "lisa", says{200, nil, isUser}, says{200, nil, me}, nil, "", "the login is one of Mona. A login can only"},
		{"nobody", "none", says{404, nil, `{}`}, says{}, nil, "", "has no account and no organization none. Nothing was sent"},
		{"a login that GitHub doesn't know", "mona", says{200, nil, isUser}, says{403, nil, `{}`}, nil, "", "whose login this is failed. Nothing was sent"},
		{"something that an organization doesn't take", "acme", says{200, nil, isOrg}, says{}, 1, "", "the API takes no size in the create"},
	} {
		script := map[string][]says{"GET /users/" + c.owner: {c.user}, "GET /user": {c.login}, "POST /user/repos": {made}, "POST /orgs/acme/repos": {made}, "GET /repos/" + c.owner + "/r": {made}}
		x.script(script)
		_, refused := x.apply(nil, object{"name": "r", "owner_path": c.owner, "repo": "r", "size": c.size})
		if (refused == "") != (c.says == "") || !strings.Contains(refused, c.says) {
			t.Errorf("%s: the create says %q, want %q in it", c.does, refused, c.says)
		}
		for _, post := range []string{"POST /user/repos", "POST /orgs/acme/repos"} {
			if n := x.asked(post); (n == 1) != (post == c.post) {
				t.Errorf("%s: %d times %s", c.does, n, post)
			}
		}
	}
}

// Datadog answers some creates with nothing but the ID and the type. What was
// sent and is never shown again is kept, so the provider reads the rest.
func TestAnAnswerWithTooLittle(t *testing.T) {
	data := func(in string) string { return thing(`"data": ` + thing(in)) }
	x := newAPI(t, made("thing_id", "string", data(`"attributes": `+thing(hasSize+`, "secret": {"type": "string"}`)), data(hasID), data(hasID+`, "attributes": `+thing(hasSize))))
	x.script(map[string][]says{
		"POST /o/mine/things":   {{201, nil, `{"data": {"id": "a7"}}`}},
		"GET /o/mine/things/a7": {{200, nil, `{"data": {"id": "a7", "attributes": {"size": 1}}}`}},
	})
	state := x.must(nil, object{"org": "mine", "thing_id": "?", "data": object{"attributes": object{"size": 1, "secret": "s"}}})
	equal(t, "data", state["data"], object{"id": "a7", "attributes": object{"size": 1, "secret": "s"}})
}

// What an answer never has is kept in the elements of a list too, by what the
// answer has of each one.
func TestWhatIsNeverShownInAList(t *testing.T) {
	list := func(in string) string { // GitHub's groups have it in an allOf
		return thing(hasID + `, "members": {"allOf": [` + listOf(thing(in)) + `]}`)
	}
	const member, title = `"value": {"type": "string"}`, `"title": {"type": "string"}`
	x := newAPI(t, made("thing_id", "string", list(member+`, `+title), list(member), list(member)))
	state := object{"org": "mine", "thing_id": "a7", "members": []any{object{"value": "a", "title": "A"}, object{"value": "b", "title": "B"}}}
	x.answers(200, `{"id": "a7", "members": [{"value": "b"}, {"value": "c"}, {"value": "a"}]}`)
	equal(t, "members", x.read(state)["members"], []any{object{"value": "b", "title": "B"}, object{"value": "c"}, object{"value": "a", "title": "A"}})
}
