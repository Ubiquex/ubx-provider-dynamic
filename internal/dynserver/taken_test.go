package dynserver

import (
	"strings"
	"testing"
)

func TestACreateNeverTakesOverWhatIsThere(t *testing.T) {
	const at = " /things/a"
	spec := one(thing(`"size": {"type": "integer"}`), "", thing(`"size": {"type": "integer"}`))
	fresh := strings.Replace(spec, `"put": {`, `"put": {"parameters": [{"name": "If-None-Match", "in": "header", "schema": {"type": "string"}}], `, 1)
	is, isnt, made := says{200, nil, `{"size": 9}`}, says{404, nil, `{}`}, says{200, nil, `{"size": 1}`}
	const box = `{"error": {"message": "The box 'b' could not be found."}}`
	for _, c := range []struct {
		does, spec string
		look, put  says
		puts       int
		says, tag  string
		marked     bool // for "nothing was sent"
	}{
		{"nothing is there", spec, isnt, made, 1, "", "", false},
		{"nothing is there, and the API knows If-None-Match", fresh, isnt, made, 1, "", "*", false},
		{"somebody's thing is there", spec, is, made, 0, "there is a test_thing at /things/a already", "", true},
		{"it comes after the read", fresh, isnt, says{412, nil, `{}`}, 1, "there is a test_thing at /things/a already", "*", false},
		{"the login can't read", spec, says{403, nil, `{}`}, made, 0, "Nothing was sent", "", true},
		{"what it is in can't be seen yet, so ubx tries again", spec, says{403, nil, box}, made, 0, "could not be found", "", false},
		{"the same from the PUT", spec, isnt, says{400, nil, box}, 1, "could not be found", "", false},
		{"the API is away", spec, says{503, nil, `{}`}, made, 0, "Nothing was sent", "", true},
	} {
		x := newAPI(t, c.spec)
		x.whole = true
		x.script(map[string][]says{"GET" + at: {c.look}, "PUT" + at: {c.put}})
		_, refused := x.apply(nil, object{"thing": "a", "size": 1})
		if c.says == "" && refused != "" || !strings.Contains(refused, c.says) || strings.Contains(c.says, "already") && !strings.Contains(refused, "adopt it") {
			t.Errorf("%s: the create says %q, want %q in it", c.does, refused, c.says)
		}
		if n := x.asked("PUT /things/a"); n != c.puts {
			t.Errorf("%s: %d PUTs, want %d", c.does, n, c.puts)
		}
		if x.marked != c.marked {
			t.Errorf("%s: the mark for nothing was sent is there: %v", c.does, x.marked)
		}
		if got := x.headers[len(x.headers)-1].Get("If-None-Match"); got != c.tag {
			t.Errorf("%s: If-None-Match is %q, want %q", c.does, got, c.tag)
		}
	}
}

// A PUT to a list makes one thing in it, which can be there already. Or it
// replaces the list, and nothing shows what that would overwrite.
func TestAPutToAList(t *testing.T) {
	rule := thing(`"size": {"type": "integer"}`)
	spec := func(takes string) string {
		ok := `"responses": {"200": {"description": "ok", "content": {"application/json": {"schema": ` + rule + `}}}}`
		return `{"openapi": "3.0.0", "info": {"title": "t", "version": "1"}, "paths": {
		  "/rules": {"get": {` + ok + `}, "put": {"requestBody": {"content": {"application/json": {"schema": ` + takes + `}}}, ` + ok + `}},
		  "/rules/{rule}": {"parameters": [{"name": "rule", "in": "path", "required": true, "schema": {"type": "string"}}],
		    "get": {` + ok + `}, "delete": {"responses": {"200": {"description": "ok"}}}}}}`
	}
	const read, put = "GET /rules/a", "PUT /rules"
	made := []says{{200, nil, `{"size": 1}`}}
	for _, c := range []struct {
		does, takes string
		look        says
		says        string
	}{
		{"nothing is there", rule, says{404, nil, `{}`}, ""},
		{"it is there", rule, says{200, nil, `{"size": 2}`}, "there is a test_rule at /rules/a already"},
		{"the PUT takes a list", thing(`"rules": {"type": "array", "items": ` + rule + `}`), says{404, nil, `{}`}, "has no way to see that. Nothing was sent"},
	} {
		x := newAPI(t, spec(c.takes))
		x.whole = true
		x.script(map[string][]says{read: {c.look}, put: made})
		_, refused := x.apply(nil, object{"rule": "a"})
		if c.says == "" && refused != "" || !strings.Contains(refused, c.says) {
			t.Errorf("%s: the create says %q, want %q in it", c.does, refused, c.says)
		}
		if n := x.asked(put); (n > 0) != (c.says == "") {
			t.Errorf("%s: %d PUTs", c.does, n)
		}
	}
}
