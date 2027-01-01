package dynserver

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// made is a type whose create is a POST to the list, and whose answers are made.
func made(param, kind, body, made, shown string) string {
	says := func(schema string) string {
		return `"responses": {"200": {"description": "ok", "content": {"application/json": {"schema": ` + schema + `}}}}`
	}
	takes := `"requestBody": {"content": {"application/json": {"schema": ` + body + `}}}`
	return `{"openapi": "3.0.0", "info": {"title": "t", "version": "1"}, "paths": {
	  "/o/{org}/things": {"parameters": [{"name": "org", "in": "path", "required": true, "schema": {"type": "string"}}],
	    "post": {` + takes + `, ` + says(made) + `}},
	  "/o/{org}/things/{` + param + `}": {
	    "parameters": [{"name": "org", "in": "path", "required": true, "schema": {"type": "string"}}, {"name": "` + param + `", "in": "path", "required": true, "schema": {"type": "` + kind + `"}}],
	    "get": {` + says(shown) + `}, "patch": {` + takes + `, ` + says(shown) + `}, "delete": {"responses": {"204": {"description": "ok"}}}}}}`
}

const (
	hasSize = `"size": {"type": "integer"}`
	hasID   = `"id": {"type": "string"}`
	hasNum  = `"id": {"type": "integer"}`
)

func listOf(schema string) string { return `{"type": "array", "items": ` + schema + `}` }

func TestTheIDComesOutOfTheAnswerToTheCreate(t *testing.T) {
	size := thing(hasSize)
	for _, c := range []struct {
		does, spec, says string
		attr             string
		id               any
		at               string // where it is read then
	}{
		{"under the name of the parameter", made("thing_id", "string", size, thing(`"thing_id": {"type": "string"}, `+hasSize), thing(`"thing_id": {"type": "string"}, `+hasSize)),
			`{"thing_id": "a7", "size": 1}`, "thing_id", "a7", "a7"},
		{"under another name", made("thing_id", "string", size, thing(hasID+`, `+hasSize), thing(hasID+`, `+hasSize)),
			`{"id": "a7", "size": 1}`, "thing_id", "a7", "a7"},
		{"a number", made("thing_id", "integer", size, thing(hasNum+`, `+hasSize), thing(hasNum+`, `+hasSize)),
			`{"id": 12345678901234567, "size": 1}`, "thing_id", "12345678901234567", "12345678901234567"},
		{"a number that has an attribute already", made("id", "integer", size, thing(hasNum+`, `+hasSize), thing(hasNum+`, `+hasSize)),
			`{"id": 12345678901234567, "size": 1}`, "id", 12345678901234567, "12345678901234567"},
		{"a number, and the key is a text", made("gpg_key_id", "integer", size, thing(`"key_id": {"type": "string"}, `+hasNum+`, `+hasSize), thing(`"key_id": {"type": "string"}, `+hasNum+`, `+hasSize)),
			`{"id": 7, "key_id": "3262EFF", "size": 1}`, "gpg_key_id", "7", "7"},
		{"inside something", made("thing_id", "string", size, thing(`"metadata": `+thing(`"uid": {"type": "string"}`)+`, `+hasSize), thing(`"metadata": `+thing(`"uid": {"type": "string"}`)+`, `+hasSize)),
			`{"metadata": {"uid": "a7"}, "size": 1}`, "thing_id", "a7", "a7"},
		{"in a list of the one that was made", made("thing_id", "string", size, thing(`"data": `+listOf(thing(hasID+`, `+hasSize))), thing(hasID+`, `+hasSize)),
			`{"data": [{"id": "a7", "size": 1}]}`, "thing_id", "a7", "a7"},
		{"a whole address", made("thing_id", "string", size, thing(hasID+`, `+hasSize), thing(hasID+`, `+hasSize)),
			`{"id": "/O/mine/things/a7", "size": 1}`, "thing_id", "a7", "a7"},
		{"only in the schema of the read", made("id", "string", thing(`"name": {"type": "string"}, `+hasSize), thing(`"name": {"type": "string"}, `+hasSize), thing(hasID+`, "name": {"type": "string"}, `+hasSize)),
			`{"id": "a7", "name": "mine", "size": 1}`, "id", "a7", "a7"},
		{"called a tag", made("thing_id", "string", size, thing(`"tag": {"type": "string"}, "name": {"type": "string"}, `+hasSize), thing(`"tag": {"type": "string"}, `+hasSize)),
			`{"tag": "a7", "name": "mine", "size": 1}`, "thing_id", "a7", "a7"},
		{"a name with a slash", made("thing_id", "string", size, thing(hasID+`, `+hasSize), thing(hasID+`, `+hasSize)),
			`{"id": "mine/a7", "size": 1}`, "thing_id", "mine/a7", "mine%2Fa7"},
	} {
		x := newAPI(t, c.spec)
		for _, a := range x.rt.Schema.Block.Attributes {
			if a.Name == c.attr && (a.Required || a.Optional || !a.Computed) {
				t.Errorf("%s: a user can set %s", c.does, c.attr)
			}
			if a.Name == "org" && !a.Required {
				t.Errorf("%s: org isn't required", c.does)
			}
		}
		x.answers(200, c.says)
		state := x.must(nil, object{"org": "mine", "size": 1, c.attr: "?"})
		equal(t, c.does+": "+c.attr, state[c.attr], c.id)
		x.answers(200, `{"size": 1}`)
		if again := x.read(state); fmt.Sprint(plain(again[c.attr])) != fmt.Sprint(plain(c.id)) {
			t.Errorf("%s: a read makes %v of %s", c.does, again[c.attr], c.attr)
		}
		x.was(request{"GET", "/o/mine/things/" + c.at, ""})

		// ubx finds it with nothing but this.
		x.answers(200, `{"size": 1}`)
		x.read(object{"org": "mine", c.attr: state[c.attr]})
		x.was(request{"GET", "/o/mine/things/" + c.at, ""})
		equal(t, c.does+": what identifies it", x.rt.IdentityAttrs(), []string{"org", c.attr})
	}
}

func TestTheIDCantBeSet(t *testing.T) {
	x := newAPI(t, made("thing_id", "string", thing(hasSize), thing(hasID+`, `+hasSize), thing(hasID+`, `+hasSize)))
	_, refused := x.answers(200, `{"id": "a7"}`).apply(nil, object{"org": "mine", "thing_id": "mine"})
	if !strings.Contains(refused, "thing_id can't be set, because the API gives it") || !strings.Contains(refused, "Nothing was sent") {
		t.Errorf("the create says %q", refused)
	}
	x.was()
}

// The user gives it if the body has to have it, or if it is a name.
func TestAnIDThatTheUserGives(t *testing.T) {
	for name, spec := range map[string]string{
		"a name": made("name", "string", thing(`"name": {"type": "string"}`), thing(`"name": {"type": "string"}`), thing(`"name": {"type": "string"}`)),
		"a name in the attributes": made("inbound", "string", `{"type": "object", "required": ["data"], "properties": {"data": {"type": "object", "required": ["attributes"], "properties": {"attributes": {"type": "object", "required": ["inbound"], "properties": {"inbound": {"type": "string"}, `+hasSize+`}}}}}}`,
			thing(`"data": `+thing(hasID+`, "attributes": `+thing(hasSize))), thing(`"data": `+thing(hasID+`, "attributes": `+thing(hasSize)))),
		"an ID that the body has to have":               made("thing_id", "string", `{"type": "object", "required": ["id"], "properties": {`+hasID+`}}`, thing(hasID), thing(hasID)),
		"a name in the address, that a body can't have": strings.NewReplacer(`{diskName}`, `{name}`, `"diskName"`, `"name"`, `"properties": {"location"`, `"properties": {"name": {"type": "string", "readOnly": true}, "location"`).Replace(disks),
	} {
		x := newAPI(t, spec)
		if x.rt.given != nil {
			t.Errorf("%s: the provider takes it from the answer", name)
		}
		for _, a := range x.rt.Schema.Block.Attributes {
			if want := x.rt.IdentityAttrs()[len(x.rt.PathParams)-1]; a.Name == want && !a.Required {
				t.Errorf("%s: %s isn't required", name, want)
			}
		}
	}
}

// The thing is there and ubx doesn't know it. That is no failure, and the text
// says what to do, without a value: the answer can have a key in it.
func TestAnAnswerWithoutTheID(t *testing.T) {
	spec := made("thing_id", "string", thing(hasSize), thing(`"thing": `+thing(hasID+`, `+hasSize)), thing(hasID+`, `+hasSize))
	for body, had := range map[string]string{
		`{"thing": {"size": 1, "secret": "made-up"}, "ok": true}`: "ok, thing{secret, size}",
		`{"thing": {"id": null}}`:                                 "thing{id}",
		`[]`:                                                      "something without names",
	} {
		x := newAPI(t, spec)
		resp, err := x.s.ApplyResourceChange(t.Context(), x.answers(201, body).creates(object{"org": "mine", "size": 1}))
		if err == nil {
			t.Errorf("%s: the create says %v, and it isn't known", body, resp)
			continue
		}
		for _, want := range []string{"POST /o/{org}/things", "thing.id", "the answer has " + had, "ubx doesn't know it", "adopt it by its thing_id or delete it"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%s: the create says %q, want %q in it", body, err, want)
			}
		}
		if strings.Contains(err.Error(), "made-up") || strings.Contains(err.Error(), "not found") {
			t.Errorf("%s: the create says %q", body, err)
		}
	}
}

func TestAChangeAndTheID(t *testing.T) {
	x := newAPI(t, made("thing_slug", "string", thing(`"name": {"type": "string"}, "size": {"type": "integer"}`), thing(`"slug": {"type": "string"}, "name": {"type": "string"}, "size": {"type": "integer"}`), thing(`"slug": {"type": "string"}, "name": {"type": "string"}, "size": {"type": "integer"}`)))
	x.answers(200, `{"slug": "a-team", "name": "A team", "size": 1}`)
	state := x.must(nil, object{"org": "mine", "name": "A team", "size": 1})
	equal(t, "thing_slug", state["thing_slug"], "a-team")
	next := func(name string, size int) object {
		return object{"org": "mine", "name": name, "size": size, "thing_slug": "?", "slug": "?"}
	}
	// The engine doesn't know in a plan what a computed one is going to be.
	x.answers(200, `{"slug": "a-team", "name": "A team", "size": 2}`)
	state = x.must(state, next("A team", 2))
	x.was(request{"PATCH", "/o/mine/things/a-team", `{"size": 2}`})
	equal(t, "thing_slug", state["thing_slug"], "a-team")

	x.answers(200, `{"size": 3}`)
	state = x.must(state, next("A team", 3))
	equal(t, "thing_slug after an answer without it", state["thing_slug"], "a-team")

	x.answers(200, `{"slug": "b-team", "name": "B team", "size": 3}`)
	state = x.must(state, next("B team", 3))
	equal(t, "thing_slug of another name", state["thing_slug"], "b-team")
	x.answers(200, `{"slug": "b-team", "name": "B team", "size": 3}`).read(state)
	x.was(request{"GET", "/o/mine/things/b-team", ""})
}

// Azure makes a restore point after its answer, and only the end has the ID.
func TestTheIDAtTheEndOfTheWork(t *testing.T) {
	point := `{"id": "/o/mine/things/a7", "size": 1}`
	for name, c := range map[string]struct {
		lines map[string][]says
		id    string
		says  string
	}{
		"the address has the thing at its end": {map[string][]says{
			"POST /o/mine/things":   {{202, loc, ``}},
			"GET /ops/1":            {{202, loc, ``}, {200, nil, point}},
			"GET /o/mine/things/a7": {{200, nil, point}}}, "a7", ""},
		"one address has the status and the other the thing": {map[string][]says{
			"POST /o/mine/things":   {{202, map[string]string{"Azure-AsyncOperation": "HOST/ops/1", "Location": "HOST/ops/2", soonAgain: "1"}, ``}},
			"GET /ops/1":            {{200, quick, `{"status": "InProgress"}`}, {200, nil, `{"status": "Succeeded"}`}},
			"GET /ops/2":            {{200, nil, point}},
			"GET /o/mine/things/a7": {{200, nil, point}}}, "a7", ""},
		"nothing has it": {map[string][]says{
			"POST /o/mine/things": {{202, loc, ``}},
			"GET /ops/1":          {{200, nil, `{"size": 1}`}}}, "", "its ID isn't in the answer"},
	} {
		x := newAPI(t, strings.Replace(made("thing_id", "string", thing(hasSize), thing(hasID+`, `+hasSize), thing(hasID+`, `+hasSize)), `"post": {`, `"post": {"x-ms-long-running-operation": true, `, 1))
		x.s.WaitLimit = 2 * time.Second
		x.script(c.lines)
		state, refused := x.apply(nil, object{"org": "mine", "size": 1, "thing_id": "?"})
		if c.says != "" && !strings.Contains(refused, c.says) || c.says == "" && refused != "" {
			t.Errorf("%s: the create says %q, want %q in it", name, refused, c.says)
		}
		if c.says == "" {
			equal(t, name, state["thing_id"], c.id)
		}
	}
}

// A PUT to a list makes a new one if the body has no ID, and overwrites the one
// that has it.
func TestAPutThatMakesAnID(t *testing.T) {
	data := thing(`"data": ` + thing(hasID+`, `+hasSize))
	x := newAPI(t, strings.Replace(made("thing_id", "string", data, data, data), `"post"`, `"put"`, 1))
	x.whole = true
	const is = `{"data": {"id": "a7", "size": 1}}`
	x.answers(200, is)
	state := x.must(nil, object{"org": "mine", "thing_id": "?", "data": object{"size": 1}})
	x.was(request{"PUT", "/o/mine/things", `{"data": {"size": 1}}`})
	equal(t, "thing_id", state["thing_id"], "a7")

	_, refused := x.answers(200, is).apply(nil, object{"org": "mine", "thing_id": "?", "data": object{"id": "a7", "size": 1}})
	x.was(request{"GET", "/o/mine/things/a7", ""})
	if !strings.Contains(refused, "there is a test_o_thing at /o/mine/things/a7 already") {
		t.Errorf("the create says %q", refused)
	}
}

// The API made it, and what it answers doesn't fit the schema.
func TestAnAnswerThatCantBeRead(t *testing.T) {
	x := newAPI(t, made("thing_id", "string", thing(hasSize), thing(hasID+`, `+hasSize), thing(hasID+`, `+hasSize)))
	resp, err := x.s.ApplyResourceChange(t.Context(), x.answers(201, `{"id": "a7", "size": {"slug": "small"}}`).creates(object{"org": "mine", "size": 1}))
	if err == nil || !strings.Contains(err.Error(), "the API made a test_o_thing") || !strings.Contains(err.Error(), "It is at /o/mine/things/a7.") {
		t.Errorf("the create says %v, %v", resp, err)
	}
}
