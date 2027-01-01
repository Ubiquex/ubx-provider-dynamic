package dynserver

import (
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"

	"github.com/ubiquex/ubx-provider-dynamic/internal/config"
	"github.com/ubiquex/ubx-provider-dynamic/internal/openapi"
	"github.com/ubiquex/ubx-provider-dynamic/internal/resourcemap"
	uschema "github.com/ubiquex/ubx-provider-dynamic/internal/schema"
)

// What the API wants and nobody can know keeps a type out too, and a name that
// the user knows doesn't.
func TestWhatIsNotOfferedAndWhy(t *testing.T) {
	const get, del, post = `"get": {`, `"delete": {`, `"post": {`
	query := `"parameters": [{"name": "mode", "in": "query", "required": true, "schema": {"type": "string"}}], `
	body := func(media, schema string) string {
		return `"requestBody": {"required": true, "content": {"` + media + `": {"schema": ` + schema + `}}}, `
	}
	takes := `"requestBody": {"content": {"application/json": {"schema": ` + thing(hasSize) + `}}}`
	fine := made("thing_id", "string", thing(hasSize), thing(hasID+`, `+hasSize), thing(hasID+`, `+hasSize))
	for _, c := range []struct{ does, spec, why string }{
		{"nothing is missing", fine, ""},
		{"a name that nothing shows", made("thing_name", "string", thing(hasSize), thing(hasSize), thing(hasSize)), ""},
		{"a delete with an empty body", strings.Replace(fine, del, del+body("application/json", `{}`), 1), ""},
		{"the query of a create", strings.Replace(fine, post, post+query, 1), "requires the query parameter mode to create it"},
		{"the query of a read", strings.Replace(fine, get, get+query, 1), "requires the query parameter mode to read it"},
		{"the query of a delete", strings.Replace(fine, del, del+query, 1), "requires the query parameter mode to delete it"},
		{"the body of a delete", strings.Replace(fine, del, del+body("application/json", `{"type": "object", "required": ["sha"], "properties": {"sha": {"type": "string"}}}`), 1), "requires a body with sha to delete it"},
		{"a form", strings.Replace(fine, takes, strings.Replace(takes, "application/json", "multipart/form-data", 1), 1), "takes multipart/form-data to create it, and no JSON"},
		{"a list and one answer", strings.Replace(fine, takes, strings.Replace(takes, thing(hasSize), listOf(thing(hasSize)), 1), 1), "doesn't answer with a list of what it made"},
		{"a list in a property", made("thing_id", "string", thing(`"data": `+listOf(thing(hasSize))), thing(`"data": `+listOf(thing(hasID+`, `+hasSize))), thing(`"data": `+thing(hasID+`, `+hasSize))), "takes a list of them in data"},
		{"an answer with nothing in it", made("thing_id", "string", thing(hasSize), "", thing(hasID+`, `+hasSize)), "the spec doesn't say where the answer has it"},
		{"a list for all of them", one(listOf(thing(hasSize)), "", thing(hasSize)), "replaces all that are there"},
		{"an ID that nothing shows", made("thing_id", "string", thing(hasSize), thing(hasSize), thing(hasSize)), "the spec doesn't say where the answer has it"},
		{"a key that is the name for nobody", made("key", "string", thing(`"name": {"type": "string"}`), thing(`"name": {"type": "string"}, "hash": {"type": "string"}`), thing(`"name": {"type": "string"}, "hash": {"type": "string"}`)), "the spec doesn't say where the answer has it"},
		{"a key that the answer has", made("key", "string", thing(`"name": {"type": "string"}`), thing(`"name": {"type": "string"}, "key": {"type": "string"}`), thing(`"name": {"type": "string"}`)), ""},
		{"an object or a text", strings.Replace(fine, takes, strings.Replace(takes, thing(hasSize), `{"oneOf": [`+thing(hasSize)+`, {"type": "string"}]}`, 1), 1), "leaves open what the create takes"},
	} {
		doc, err := openapi.Parse([]byte(c.spec), nil)
		if err != nil {
			t.Fatal(c.does, err)
		}
		uschema.FindKinds(doc)
		all, _, err := resourcemap.Discover(doc, "test")
		if err != nil || len(all) != 1 {
			t.Fatalf("%s: %d types, %v", c.does, len(all), err)
		}
		if why := NotOffered(doc, all[0]); (why == "") != (c.why == "") || !strings.Contains(why, c.why) {
			t.Errorf("%s: %q, want %q in it", c.does, why, c.why)
		}
	}
}

// ubx would say that a thing without a delete is gone, and it is still there. So
// there is no such type, and whoever asks for one hears why.
func TestATypeWithoutADeleteIsNotOffered(t *testing.T) {
	spec := strings.Replace(one(thing(vm), "", thing(vm)), `"delete"`, `"x-delete"`, 1)
	doc, err := openapi.Parse([]byte(spec), nil)
	if err != nil {
		t.Fatal(err)
	}
	built, notes, err := Build(doc, "test", config.Provider{})
	if err != nil || len(built) != 0 {
		t.Fatalf("%d types are offered, and the error is %v", len(built), err)
	}
	const why = "the API has no way to delete it"
	if !slices.ContainsFunc(notes, func(n string) bool { return strings.Contains(n, "test_thing: not offered, because "+why) }) {
		t.Errorf("no note says why: %q", notes)
	}
	s := &Server{ProviderName: "test", NotOffered: func(typeName string) string {
		if typeName == "test_thing" {
			return why
		}
		return ""
	}}
	for typeName, want := range map[string]string{"test_thing": why, "test_other": `unknown resource type "test_other"`} {
		resp, err := s.PlanResourceChange(t.Context(), &tfprotov6.PlanResourceChangeRequest{TypeName: typeName})
		if err != nil || len(resp.Diagnostics) != 1 || !strings.HasSuffix(strings.TrimSuffix(resp.Diagnostics[0].Detail, ", so it can't be managed"), want) {
			t.Errorf("%s: %+v, %v", typeName, resp, err)
		}
	}
}
