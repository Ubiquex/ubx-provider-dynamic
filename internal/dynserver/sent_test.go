package dynserver

import (
	"strings"
	"testing"
)

// one is a spec with one type, at /things/{thing}. put and patch are the
// schemas of the two bodies, and patch can be empty. answer is the schema of
// all answers.
func one(put, patch, answer string) string {
	ok := `"responses": {"200": {"description": "ok", "content": {"application/json": {"schema": ` + answer + `}}}}`
	body := func(s string) string {
		return `"requestBody": {"content": {"application/json": {"schema": ` + s + `}}}`
	}
	ops := `"get": {` + ok + `}, "put": {` + body(put) + `, ` + ok + `}, "delete": {"responses": {"200": {"description": "ok"}}}`
	if patch != "" {
		ops += `, "patch": {` + body(patch) + `, ` + ok + `}`
	}
	return `{"openapi": "3.0.0", "info": {"title": "t", "version": "1"}, "servers": [{"url": "https://management.azure.com"}],
	 "paths": {"/things/{thing}": {"parameters": [{"name": "thing", "in": "path", "required": true, "schema": {"type": "string"}}], ` + ops + `}}}`
}

// thing is an object schema with these properties.
func thing(props string) string { return `{"type": "object", "properties": {` + props + `}}` }

func TestWhatNobodySetAndWhatTheAPISetsIsNotSent(t *testing.T) {
	const disk = `{"type": "object", "properties": {"lun": {"type": "integer"}, "sizeGB": {"type": "integer"}, "state": {"type": "string", "readOnly": true}}}`
	x := newAPI(t, one(thing(`"id": {"type": "string", "readOnly": true}, "siteId": {"type": "string", "x-ms-mutability": ["read"]}, "properties": `+thing(`
	  "size": {"type": "string"}, "note": {"type": "string"}, "vmId": {"type": "string", "readOnly": true},
	  "status": `+thing(`"phase": {"type": "string", "readOnly": true}, "goal": {"type": "string"}`)+`,
	  "logs": `+thing(`"level": {"type": "string"}`)+`,
	  "free": {"type": "object"},
	  "disks": {"type": "array", "items": `+disk+`},
	  "byName": {"type": "object", "additionalProperties": `+disk+`}`)), "",
		thing(`"id": {"type": "string"}, "siteId": {"type": "string", "x-ms-mutability": ["read"]}, "properties": `+thing(`"size": {"type": "string"}`)))) // the answer has less
	made := object{"thing": "a", "id": "?", "site_id": "?", "properties": object{
		"size": "s", "status": object{}, "logs": object{}, "free": object{"mine": nil},
		"disks": []any{object{"lun": 1}}, "by_name": object{"big_one": object{"size_gb": 5}},
	}}
	x.answers(200, `{"id": "/things/a", "siteId": "7", "properties": {"size": "s"}}`)
	x.must(nil, made)
	x.was(request{"PUT", "/things/a", `{"properties": {"size": "s", "status": {}, "logs": {}, "free": {"mine": null}, "disks": [{"lun": 1}], "byName": {"big_one": {"sizeGB": 5}}}}`})

	// What the API has set on the way is in the state, and doesn't go back.
	has := object{"thing": "a", "id": "/things/a", "site_id": "7", "properties": object{
		"size": "s", "vm_id": "9", "status": object{"phase": "up"}, "disks": []any{object{"lun": 1, "state": "attached"}},
		"by_name": object{"big_one": object{"size_gb": 5, "state": "attached"}},
	}}
	next := x.with(has, object{"properties": x.with(has["properties"].(object), object{"size": "m"})})
	x.answers(200, `{"id": "/things/a", "properties": {"size": "m"}}`)
	x.must(has, next)
	x.was(request{"PUT", "/things/a", `{"properties": {"size": "m", "disks": [{"lun": 1}], "byName": {"big_one": {"sizeGB": 5}}}}`})
	for _, a := range x.rt.Schema.Block.Attributes {
		if a.Name == "site_id" && (!a.Computed || a.Optional || a.Required) {
			t.Error("the schema lets a user write site_id, which the API only shows")
		}
	}
}

// The answer calls a property read-only, and the request requires it.
func TestTheRequestSaysWhatCanBeSent(t *testing.T) {
	x := newAPI(t, one(thing(`"properties": `+thing(`"userName": {"type": "string"}`)), "", thing(`"properties": `+thing(`"userName": {"type": "string", "readOnly": true}`))))
	x.answers(200, `{"properties": {"userName": "u"}}`).must(nil, object{"thing": "a", "properties": object{"user_name": "u"}})
	x.was(request{"PUT", "/things/a", `{"properties": {"userName": "u"}}`})
}

// Something that the create has no place for isn't left out in silence.
func TestWhatTheCreateCannotSayIsRefused(t *testing.T) {
	x := newAPI(t, one(thing(`"properties": `+thing(`"size": {"type": "string"}`)), thing(`"properties": `+thing(`"size": {"type": "string"}, "backup": {"type": "boolean"}`)),
		thing(`"properties": `+thing(`"size": {"type": "string"}, "backup": {"type": "boolean"}`))))
	x.answers(200, `{}`)
	_, refused := x.apply(nil, object{"thing": "a", "properties": object{"size": "s", "backup": true}})
	if want := "takes no properties.backup"; !strings.Contains(refused, want) {
		t.Errorf("the create says %q, want %q in it", refused, want)
	}
	x.was()
}

// The body of a change can say less of an object than the create does.
func TestAChangeThatSaysNothingAboutAnObject(t *testing.T) {
	disk := thing(`"properties": ` + thing(`"diskSize": {"type": "integer"}, "vmId": {"type": "string", "readOnly": true}`))
	x := newAPI(t, one(disk, thing(`"properties": {"type": "object"}`), disk))
	x.answers(200, `{"properties": {"diskSize": 2, "vmId": "9"}}`)
	x.must(object{"thing": "a", "properties": object{"disk_size": 1, "vm_id": "9"}}, object{"thing": "a", "properties": object{"disk_size": 2, "vm_id": "9"}})
	x.was(request{"PATCH", "/things/a", `{"properties": {"diskSize": 2}}`})
}
