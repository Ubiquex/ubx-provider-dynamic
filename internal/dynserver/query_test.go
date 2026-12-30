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

	x = newAPI(t, spec(`{"name": "mode", "in": "query", "required": true, "schema": {"type": "string", "enum": ["a", "b"]}}`))
	x.answers(200, `{}`)
	_, refused := x.apply(thing, nil)
	if want := "requires the query parameter mode"; !strings.Contains(refused, want) {
		t.Errorf("the delete says %q, want %q in it", refused, want)
	}
	x.was()
	if notes := queryNotes(x.rt); len(notes) != 1 || !strings.Contains(notes[0], "delete requires the query parameter mode") {
		t.Errorf("the notes are %q", notes)
	}
}
