package dynserver

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"

	"github.com/ubiquex/ubx-provider-dynamic/internal/openapi"
	"github.com/ubiquex/ubx-provider-dynamic/internal/resourcemap"
)

const said = `"success": {"type": "boolean"}, "errors": {"type": "array", "items": {"type": "object", "properties": {"code": {"type": "integer"}, "message": {"type": "string"}}}}`

func TestTheSchemaIsWhatIsInTheWrapper(t *testing.T) {
	zone := thing(hasID + `, ` + hasSize)
	for _, c := range []struct {
		does, takes, made, shown string
		attrs                    []string
		sent, says               string
		state                    object
	}{
		{"result of Cloudflare", thing(hasSize), thing(`"result": ` + zone + `, ` + said), thing(`"result": ` + zone + `, ` + said),
			[]string{"id", "org", "size", "thing_id"},
			`{"size": 1}`, `{"success": true, "errors": [], "result": {"id": "a7", "size": 1}}`, object{"org": "mine", "thing_id": "a7", "id": "a7", "size": 1}},
		{"with a result_info", thing(hasSize), thing(`"result": ` + zone + `, "result_info": ` + thing(`"count": {"type": "integer"}`) + `, ` + said), thing(`"result": ` + zone + `, ` + said),
			[]string{"id", "org", "size", "thing_id"},
			`{"size": 1}`, `{"success": true, "result": {"id": "a7", "size": 1}}`, object{"org": "mine", "thing_id": "a7", "id": "a7", "size": 1}},
		{"the one object of DigitalOcean", thing(hasSize), thing(`"droplet": ` + zone), thing(`"droplet": ` + zone),
			[]string{"id", "org", "size", "thing_id"},
			`{"size": 1}`, `{"droplet": {"id": "a7", "size": 1}}`, object{"org": "mine", "thing_id": "a7", "id": "a7", "size": 1}},
		{"one with a property of its own name", thing(hasSize + `, "endpoint": {"type": "string", "readOnly": true}`), thing(`"endpoint": ` + thing(hasID+`, `+hasSize+`, "endpoint": {"type": "string"}`)), thing(`"endpoint": ` + thing(hasID+`, `+hasSize+`, "endpoint": {"type": "string"}`)),
			[]string{"endpoint", "id", "org", "size", "thing_id"},
			`{"size": 1}`, `{"endpoint": {"id": "a7", "size": 1, "endpoint": "a.example.com"}}`, object{"org": "mine", "thing_id": "a7", "id": "a7", "size": 1, "endpoint": "a.example.com"}},
		{"one in the other, and only in the answer to a read", thing(hasSize), thing(`"result": ` + zone + `, ` + said), thing(`"result": ` + thing(`"tunnel": `+zone) + `, ` + said),
			[]string{"id", "org", "size", "thing_id"},
			`{"size": 1}`, `{"success": true, "result": {"id": "a7", "size": 1, "tunnel": {"id": "a7", "size": 1}}}`, object{"org": "mine", "thing_id": "a7", "id": "a7", "size": 1}},
		{"nothing at GitHub", thing(hasSize), zone, zone,
			[]string{"id", "org", "size", "thing_id"},
			`{"size": 1}`, `{"id": "a7", "size": 1}`, object{"org": "mine", "thing_id": "a7", "id": "a7", "size": 1}},
	} {
		x := newAPI(t, made("thing_id", "string", c.takes, c.made, c.shown))
		var attrs []string
		for _, a := range x.rt.Schema.Block.Attributes {
			attrs = append(attrs, a.Name)
		}
		slices.Sort(attrs)
		equal(t, c.does+": the attributes", attrs, c.attrs)
		x.answers(200, c.says)
		state := x.must(nil, object{"org": "mine", "size": 1, "thing_id": "?", "id": "?"})
		equal(t, c.does+": the state after a create", state, c.state)
		x.was(request{"POST", "/o/mine/things", c.sent})
		equal(t, c.does+": the state after a read", x.answers(200, c.says).read(state), c.state)
	}
}

// Datadog takes data and shows data, so it is a part of the thing.
func TestAWrapperOfTheRequestTooStays(t *testing.T) {
	data := `"data": ` + thing(hasID+`, "attributes": `+thing(hasSize))
	x := newAPI(t, made("thing_id", "string", thing(data), thing(data), thing(data)))
	x.answers(200, `{"data": {"id": "a7", "attributes": {"size": 1}}}`)
	state := x.must(nil, object{"org": "mine", "thing_id": "?", "data": object{"attributes": object{"size": 1}}})
	x.was(request{"POST", "/o/mine/things", `{"data": {"attributes": {"size": 1}}}`})
	equal(t, "the state", state, object{"org": "mine", "thing_id": "a7", "data": object{"id": "a7", "attributes": object{"size": 1}}})
}

// The answer to a write can have less than the thing, or something else. Then a
// read has what is there.
func TestAnAnswerThatIsntTheThing(t *testing.T) {
	zone := thing(hasID + `, ` + hasSize)
	for name, c := range map[string]struct{ made, says string }{
		"only the ID":     {thing(`"result": ` + thing(hasID) + `, ` + said), `{"success": true, "result": {"id": "a7"}}`},
		"the ID as text":  {thing(`"result": {"type": "string"}, ` + said), `{"success": true, "result": "a7"}`},
		"a list with one": {thing(`"result": ` + listOf(zone) + `, ` + said), `{"success": true, "result": [{"id": "a7", "size": 1}]}`},
	} {
		x := newAPI(t, made("thing_id", "string", thing(hasSize), c.made, thing(`"result": `+zone+`, `+said)))
		x.script(map[string][]says{
			"POST /o/mine/things": {{200, nil, c.says}},
			// A new thing can take a moment to show up.
			"GET /o/mine/things/a7": {{404, quick, `{}`}, {200, nil, `{"success": true, "result": {"id": "a7", "size": 1}}`}},
		})
		state := x.must(nil, object{"org": "mine", "size": 1, "thing_id": "?", "id": "?"})
		equal(t, name, state, object{"org": "mine", "thing_id": "a7", "id": "a7", "size": 1})
	}
}

// Cloudflare: "success: Whether the API call was successful."
func TestANoWithA200(t *testing.T) {
	zone := `"result": ` + thing(hasID+`, `+hasSize) + `, ` + said
	spec := strings.Replace(made("thing_id", "string", thing(hasSize), thing(zone), thing(zone)),
		`"delete": {"responses": {"204": {"description": "ok"}}}`, `"delete": {"responses": {"200": {"description": "ok", "content": {"application/json": {"schema": `+thing(said)+`}}}}}`, 1)
	const no = `{"success": false, "errors": [{"code": 1004, "message": "the zone is held"}], "result": null}`
	x := newAPI(t, spec)
	is := object{"org": "mine", "thing_id": "a7", "id": "a7", "size": 1}
	refused := map[string]string{}
	x.answers(200, no)
	_, refused["create"] = x.apply(nil, object{"org": "mine", "size": 1, "thing_id": "?", "id": "?"})
	if len(x.got) != 1 {
		t.Errorf("the create was sent %d times", len(x.got))
	}
	_, refused["change"] = x.apply(is, object{"org": "mine", "size": 2, "thing_id": "?", "id": "?"})
	_, refused["delete"] = x.apply(is, nil)
	r := x.reads(is)
	refused["read"] = r
	for what, says := range refused {
		if !strings.Contains(says, "the zone is held") || strings.Contains(says, "isn't in the answer") {
			t.Errorf("the %s says %q", what, says)
		}
	}
}

// A data source has no request to compare with.
func TestTheThingInTheAnswerOfADataSource(t *testing.T) {
	const worked = `"success": {"type": "boolean"}, "errors": {"type": "array", "items": {"type": "string"}}`
	spec := `{"openapi": "3.0.0", "info": {"title": "t", "version": "1"}, "paths": {
	  "/writes": {"post": {"requestBody": {"content": {"application/json": {"schema": ` + thing(`"data": `+thing(hasSize)) + `}}}, "responses": {"200": {"description": "ok"}}}},
	  "/plans/{plan}": {"get": {"operationId": "getPlan", "parameters": [{"name": "plan", "in": "path", "required": true, "schema": {"type": "string"}}],
	    "responses": {"200": {"description": "ok", "content": {"application/json": {"schema": ` + thing(worked+`, "result": `+thing(hasSize)) + `}}}}}},
	  "/wrong": {"post": {"requestBody": {"content": {"application/json": {"schema": ` + thing(worked+`, "result": `+thing(hasSize)) + `}}}, "responses": {"200": {"description": "ok"}}}}}}`
	doc, err := openapi.Parse([]byte(spec), nil)
	if err != nil {
		t.Fatal(err)
	}
	inside := InAnswers(doc)
	one := thing(hasID + `, ` + hasSize)
	for _, c := range []struct{ does, answer, has string }{
		{"beside success", thing(worked + `, "result": ` + one), "id size"},
		{"beside success, without an ID", thing(worked + `, "result": ` + thing(hasSize) + `, "result_info": ` + thing(hasSize)), "size"},
		{"alone", thing(`"droplet": ` + one), "id size"},
		{"a list", thing(worked + `, "result": ` + listOf(one)), "errors result success"},
		{"beside something else", thing(`"count": {"type": "integer"}, "droplet": ` + one), "count droplet"},
		{"beside success and something else", thing(worked + `, "enabled": {"type": "boolean"}, "result_info": ` + thing(hasSize)), "enabled errors result_info success"},
		{"in data, as in the requests", thing(`"data": ` + one), "data"},
	} {
		s := &openapi3.Schema{}
		if err := json.Unmarshal([]byte(c.answer), s); err != nil {
			t.Fatal(err)
		}
		equal(t, c.does, strings.Join(slices.Sorted(maps.Keys(propertiesOf(inside(s)))), " "), c.has)
	}
	all, _, err := resourcemap.BuildDataSources(doc, "x", inside)
	if err != nil || len(all) != 1 {
		t.Fatalf("%d data sources: %v", len(all), err)
	}
	for name, ds := range all {
		var has []string
		for _, a := range ds.Schema.Block.Attributes {
			has = append(has, a.Name)
		}
		slices.Sort(has)
		equal(t, name, strings.Join(has, " "), "plan size")
	}
}
