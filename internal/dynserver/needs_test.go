package dynserver

import (
	"strings"
	"testing"
)

func TestRequiredQueryParameters(t *testing.T) {
	spec := func(more string) string {
		s := strings.Replace(machine, `"parameters": [`, `"parameters": [{"name": "api-version", "in": "query", "required": true, "schema": {"type": "string"}}, {"name": "$expand", "in": "query", "schema": {"type": "string"}}, `, 1)
		return strings.Replace(s, `"delete": {`, `"delete": {"parameters": [`+more+`], `, 1)
	}
	thing := object{"groupName": "g", "machineName": "m", "os_type": "Linux"}
	const at = "/groups/g/machines/m?api-version="

	x := newAPI(t, spec(`{"name": "api-version", "in": "query", "required": true, "schema": {"type": "string", "enum": ["2015-11-01"]}}, {"name": "kind", "in": "query", "required": true, "schema": {"type": "string", "enum": ["a b"]}}`))
	state := x.answers(200, `{"osType": "Linux"}`).must(nil, thing)
	x.read(state)
	x.must(state, x.with(state, object{"os_type": "Windows"}))
	x.must(state, nil)
	x.was(request{"PUT", at + "2025-01-01", `{"osType": "Linux"}`}, request{"GET", at + "2025-01-01", ""},
		request{"PUT", at + "2025-01-01", `{"osType": "Windows"}`}, request{"DELETE", at + "2015-11-01&kind=a+b", ""})

	// Without the delete there would be no such type.
	x = newAPI(t, strings.Replace(spec(""), `"put": {`, `"patch": {"parameters": [{"name": "mode", "in": "query", "required": true, "schema": {"type": "string", "enum": ["a", "b"]}}], "requestBody": {"content": {"application/json": {"schema": {"type": "object", "properties": {"osType": {"type": "string"}}}}}}, "responses": {"200": {"description": "ok"}}}, "put": {`, 1))
	x.answers(200, `{}`)
	_, refused := x.apply(thing, x.with(thing, object{"os_type": "Windows"}))
	if want := "requires the query parameter mode"; !strings.Contains(refused, want) {
		t.Errorf("the change says %q, want %q in it", refused, want)
	}
	x.was()
	if notes := queryNotes(x.rt); len(notes) != 1 || !strings.Contains(notes[0], "update requires the query parameter mode") {
		t.Errorf("the notes are %q", notes)
	}
}

// The scope of a lock is a path in itself. The name of the lock is one part of
// it, whatever is in it.
func TestAScopeKeepsItsSlashes(t *testing.T) {
	x := newAPI(t, strings.NewReplacer("/things/{thing}", "/{scope}/locks/{thing}",
		`"parameters": [`, `"parameters": [{"name": "scope", "in": "path", "required": true, "x-ms-skip-url-encoding": true, "schema": {"type": "string"}}, `).
		Replace(one(thing(`"level": {"type": "string"}`), "", thing(`"level": {"type": "string"}`))))
	lock := object{"scope": "/subscriptions/1/resourceGroups/g", "thing": "a/b", "level": "l"}
	x.answers(200, `{"level": "l"}`)
	state := x.must(nil, lock)
	x.read(state)
	x.must(state, nil)
	const at = "/subscriptions/1/resourceGroups/g/locks/a%2Fb"
	x.was(request{"PUT", at, `{"level": "l"}`}, request{"GET", at, ""}, request{"DELETE", at, ""})

	for _, scope := range []string{"subscriptions/1/../2", "subscriptions/1?x=y", "subscriptions/1#x"} {
		x.answers(200, `{}`)
		if _, refused := x.apply(nil, x.with(lock, object{"scope": scope})); !strings.Contains(refused, "Nothing was sent") {
			t.Errorf("a create in %s says %q", scope, refused)
		}
		x.was()
	}
}
