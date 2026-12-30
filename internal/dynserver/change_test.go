package dynserver

import (
	"strings"
	"testing"
)

const (
	vm    = `"location": {"type": "string"}, "tags": {"type": "object", "additionalProperties": {"type": "string"}}, "properties": {"type": "object", "required": ["owner"], "properties": {"size": {"type": "string"}, "owner": {"type": "string"}, "vmId": {"type": "string", "readOnly": true}, "disk": {"type": "object", "properties": {"sizeGB": {"type": "integer"}, "tier": {"type": "string"}}}, "zones": {"type": "array", "items": {"type": "string"}}}}`
	tags  = `"tags": {"type": "object", "additionalProperties": {"type": "string"}}`
	at1   = "/things/a"
	vmHas = `{"location": "x", "tags": {"a": "1", "b": "2"}, "properties": {"size": "s", "owner": "o", "vmId": "9", "disk": {"sizeGB": 1, "tier": "t"}, "zones": ["1"]}}`
)

func vmState() object {
	return object{"thing": "a", "location": "x", "tags": object{"a": "1", "b": "2"},
		"properties": object{"size": "s", "owner": "o", "vm_id": "9", "disk": object{"size_gb": 1, "tier": "t"}, "zones": []any{"1"}}}
}

func inside(x *api, state object, more object) object {
	return x.with(state, object{"properties": x.with(state["properties"].(object), more)})
}

// In Azure a PATCH says a change that both operations can say, a PUT says one
// that a PATCH has no place for, and it is a PUT that takes something out.
func TestWhichOperationSaysTheChange(t *testing.T) {
	x := newAPI(t, one(thing(vm), thing(vm), thing(vm)))
	small := newAPI(t, one(thing(vm), thing(tags), thing(vm)))
	// The PATCH says what is in properties, and the schema has no attribute for it.
	odd := newAPI(t, one(thing(vm), thing(tags+`, "properties": {"type": "object", "properties": {"mode": {"type": "string"}}}`), thing(vm)))
	for _, c := range []struct {
		what   string
		x      *api
		next   func(x *api) object
		method string
		body   string
	}{
		{"a value inside an object", x, func(x *api) object { return inside(x, vmState(), object{"size": "m"}) }, "PATCH", `{"properties": {"size": "m", "owner": "o"}}`},
		{"a value two objects deep", x, func(x *api) object { return inside(x, vmState(), object{"disk": object{"size_gb": 2, "tier": "t"}}) }, "PATCH", `{"properties": {"owner": "o", "disk": {"sizeGB": 2}}}`},
		{"a list goes as a whole", x, func(x *api) object { return inside(x, vmState(), object{"zones": []any{"1", "2"}}) }, "PATCH", `{"properties": {"owner": "o", "zones": ["1", "2"]}}`},
		{"one more tag", x, func(x *api) object {
			return x.with(vmState(), object{"tags": object{"a": "1", "b": "2", "c": "3"}})
		}, "PATCH", `{"tags": {"a": "1", "b": "2", "c": "3"}}`},
		{"something that isn't known stays", x, func(x *api) object { return x.with(inside(x, vmState(), object{"size": "m"}), object{"tags": "?"}) }, "PATCH", `{"properties": {"size": "m", "owner": "o"}}`},
		{"a tag is gone", x, func(x *api) object { return x.with(vmState(), object{"tags": object{"a": "1"}}) }, "PUT",
			`{"location": "x", "tags": {"a": "1"}, "properties": {"size": "s", "owner": "o", "disk": {"sizeGB": 1, "tier": "t"}, "zones": ["1"]}}`},
		{"a value inside is gone", x, func(x *api) object { return inside(x, vmState(), object{"disk": object{"size_gb": 1}}) }, "PUT",
			`{"location": "x", "tags": {"a": "1", "b": "2"}, "properties": {"size": "s", "owner": "o", "disk": {"sizeGB": 1}, "zones": ["1"]}}`},
		{"an attribute is gone", x, func(x *api) object { return x.with(vmState(), object{"tags": nil}) }, "PUT",
			`{"location": "x", "properties": {"size": "s", "owner": "o", "disk": {"sizeGB": 1, "tier": "t"}, "zones": ["1"]}}`},
		{"a PATCH that is for the tags", small, func(x *api) object { return x.with(vmState(), object{"tags": object{"a": "2", "b": "2"}}) }, "PATCH", `{"tags": {"a": "2", "b": "2"}}`},
		{"and has no place for the size", small, func(x *api) object { return inside(x, vmState(), object{"size": "m"}) }, "PUT",
			`{"location": "x", "tags": {"a": "1", "b": "2"}, "properties": {"size": "m", "owner": "o", "disk": {"sizeGB": 1, "tier": "t"}, "zones": ["1"]}}`},
		{"nor has one that has something else in the object", odd, func(x *api) object { return inside(x, vmState(), object{"size": "m"}) }, "PUT",
			`{"location": "x", "tags": {"a": "1", "b": "2"}, "properties": {"size": "m", "owner": "o", "disk": {"sizeGB": 1, "tier": "t"}, "zones": ["1"]}}`},
	} {
		t.Run(c.what, func(t *testing.T) {
			c.x.t = t
			c.x.answers(200, `{"location": "y"}`)
			c.x.must(vmState(), c.next(c.x))
			c.x.was(request{c.method, at1, c.body})
		})
	}
}

// Where there is only a merge patch, a null takes something out.
func TestANullTakesItOut(t *testing.T) {
	spec := strings.Replace(one(thing(vm), thing(vm), thing(vm)), `"patch": {`, `"patch": {"x-kubernetes-action": "patch", `, 1)
	spec = strings.Replace(spec, "https://management.azure.com", "https://example.com", 1)
	x := newAPI(t, spec)
	x.rt.Updates = x.rt.Updates[:1]
	for _, c := range []struct {
		what string
		next object
		body string
	}{
		{"an attribute", x.with(vmState(), object{"tags": nil}), `{"tags": null}`},
		{"a key", x.with(vmState(), object{"tags": object{"b": "3"}}), `{"tags": {"a": null, "b": "3"}}`},
		{"a value inside", inside(x, vmState(), object{"disk": object{"size_gb": 2}}), `{"properties": {"disk": {"sizeGB": 2, "tier": null}}}`},
		{"an object", inside(x, vmState(), object{"disk": nil}), `{"properties": {"disk": null}}`},
	} {
		x.answers(200, `{"location": "y"}`)
		x.must(vmState(), c.next)
		x.was(request{"PATCH", at1, c.body})
	}
}

// If the API can't take something out, the user hears of it.
func TestWhatCannotBeTakenOutIsRefused(t *testing.T) {
	spec := func(note string) string { // a PATCH that is no merge patch, and nothing else
		s := one(thing(`"note": {"type": "string"`+note+`}, "size": {"type": "string"}`), thing(`"note": {"type": "string"`+note+`}, "size": {"type": "string"}`), thing(`"note": {"type": "string"}, "size": {"type": "string"}`))
		return strings.Replace(s, "https://management.azure.com", "https://example.com", 1)
	}
	has := object{"thing": "a", "note": "n", "size": "s"}
	x := newAPI(t, spec(""))
	x.rt.Updates = x.rt.Updates[:1]
	x.answers(200, `{}`)
	if _, refused := x.apply(has, x.with(has, object{"note": nil})); !strings.Contains(refused, "say what becomes of note. Nothing was sent") {
		t.Errorf("the change says %q", refused)
	}
	x.was()

	x = newAPI(t, spec(`, "nullable": true`))
	x.answers(200, `{"size": "s"}`)
	state := x.must(has, x.with(has, object{"note": nil}))
	x.was(request{"PATCH", at1, `{"note": null}`})
	equal(t, "the state", state, object{"thing": "a", "size": "s"})

	// What a request requires can't be missing in it.
	x = newAPI(t, one(`{"type": "object", "required": ["note"], "properties": {"note": {"type": "string"}}}`, "", thing(`"note": {"type": "string"}`)))
	x.answers(200, `{}`)
	if _, refused := x.apply(object{"thing": "a", "note": "n"}, object{"thing": "a"}); !strings.Contains(refused, "say what becomes of note") {
		t.Errorf("the change says %q", refused)
	}
	x.was()
}

// Some services leave alone what a PUT doesn't mention.
func TestWhatTheAPIKeepsIsNotReportedAsTakenOut(t *testing.T) {
	x := newAPI(t, one(thing(vm), "", thing(vm)))
	x.answers(200, vmHas)
	if _, refused := x.apply(vmState(), x.with(vmState(), object{"tags": nil})); !strings.Contains(refused, "still shows what was there") || !strings.Contains(refused, "tags") {
		t.Errorf("the change says %q", refused)
	}
	// With something else in the change the state says what is still there.
	state := x.answers(200, strings.Replace(vmHas, `"s"`, `"m"`, 1)).must(vmState(), inside(x, x.with(vmState(), object{"tags": nil}), object{"size": "m"}))
	equal(t, "the state", state, inside(x, vmState(), object{"size": "m"}))
}

func TestNothingToChange(t *testing.T) {
	x := newAPI(t, one(thing(vm), "", thing(vm)))
	x.answers(200, `{}`)
	equal(t, "the state of no change", x.must(vmState(), vmState()), vmState())
	for next, want := range map[string]object{
		"Only the API sets what is changed in properties":      inside(x, vmState(), object{"vm_id": "8"}),
		"There is no value for location. A null takes it out.": x.with(vmState(), object{"location": "?"}),
	} {
		if _, refused := x.apply(vmState(), want); !strings.Contains(refused, next) {
			t.Errorf("the change says %q, want %q in it", refused, next)
		}
	}
	x.was()
}
