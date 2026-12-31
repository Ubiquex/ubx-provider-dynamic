package resourcemap

import (
	"slices"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
)

// place adds a collection and its things to a document. All of them answer with
// the schema called schema.
func placed(doc *openapi3.T, schema, collection string, ops ...string) {
	ref := openapi3.NewSchemaRef("#/components/schemas/"+schema, openapi3.NewObjectSchema())
	thing := &openapi3.PathItem{Get: &openapi3.Operation{Responses: responses200(ref)}}
	above := &openapi3.PathItem{}
	for _, o := range ops {
		switch o {
		case "POST":
			above.Post = &openapi3.Operation{Responses: responses201(ref)}
		case "DELETE":
			thing.Delete = &openapi3.Operation{}
		}
	}
	doc.Paths.Set(collection, above)
	doc.Paths.Set(collection+"/{id}", thing)
}

func document() *openapi3.T {
	return &openapi3.T{OpenAPI: "3.0.3", Info: &openapi3.Info{Title: "t", Version: "1"}, Paths: openapi3.NewPaths()}
}

func namesAt(t *testing.T, doc *openapi3.T) (map[string]string, []Note) {
	t.Helper()
	all, notes, err := Discover(doc, "one")
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, r := range all {
		out[strings.TrimSuffix(r.ReadPath, "/{id}")] = r.TypeName
	}
	return out, notes
}

// Things in several places are several types, also if they all answer with the
// same schema. Before, the first path had the name and the others were gone.
func TestTheSameSchemaInTwoPlaces(t *testing.T) {
	doc := document()
	placed(doc, "ruleset", "/accounts/{a}/rulesets", "POST", "DELETE")
	placed(doc, "ruleset", "/zones/{z}/rulesets", "POST", "DELETE")
	placed(doc, "ruleset", "/v2/zones/{z}/rulesets", "POST", "DELETE")
	names, _ := namesAt(t, doc)
	for at, want := range map[string]string{
		"/v2/zones/{z}/rulesets": "one_ruleset", // the newest version
		"/accounts/{a}/rulesets": "one_account_ruleset",
		"/zones/{z}/rulesets":    "one_zone_ruleset",
	} {
		if names[at] != want {
			t.Errorf("%s is %q, want %q", at, names[at], want)
		}
	}
}

// What can't be deleted isn't offered, so it doesn't take a name from something
// that is, and it can go without one.
func TestWhatIsNotOfferedChoosesLast(t *testing.T) {
	doc := document()
	placed(doc, "a", "/accounts/{a}/things", "POST")
	placed(doc, "b", "/zones/{z}/things", "POST", "DELETE")
	names, _ := namesAt(t, doc)
	if names["/zones/{z}/things"] != "one_thing" || names["/accounts/{a}/things"] != "one_account_thing" {
		t.Error(names)
	}
}

// A path that can be read and deleted and has no type has a note that says why.
func TestEveryPathWithoutATypeSaysWhy(t *testing.T) {
	doc := document()
	placed(doc, "a", "/things", "DELETE")
	doc.Paths.Set("/setting", &openapi3.PathItem{Get: &openapi3.Operation{}, Delete: &openapi3.Operation{}})
	doc.Paths.Set("/empty/{id}", &openapi3.PathItem{Get: &openapi3.Operation{}, Delete: &openapi3.Operation{}})
	proxy := &openapi3.Operation{Extensions: map[string]any{"x-kubernetes-action": "connect"}}
	doc.Paths.Set("/proxy/{path}", &openapi3.PathItem{Get: proxy, Delete: proxy, Post: proxy})
	_, notes := namesAt(t, doc)
	for path, want := range map[string]string{
		"/things/{id}":  "nothing in the spec creates it",
		"/setting":      "doesn't end with an ID",
		"/empty/{id}":   "doesn't say what a read answers with",
		"/proxy/{path}": "passes a request on",
	} {
		if !slices.ContainsFunc(notes, func(n Note) bool { return n.Path == path && n.NoType && strings.Contains(n.Detail, want) }) {
			t.Errorf("nothing says about %s that %q: %+v", path, want, notes)
		}
	}
}

// The name of a schema is in no name of a type. So a spec that renames all of
// its schemas gives the same names.
func TestASchemaThatIsRenamed(t *testing.T) {
	var before map[string]string
	for _, schema := range []string{"thing", "Thing_Response-2", "openapi.v3.ThingContract"} {
		doc := document()
		placed(doc, schema, "/accounts/{a}/things", "POST", "DELETE")
		placed(doc, schema, "/zones/{z}/things", "POST", "DELETE")
		names, _ := namesAt(t, doc)
		if before == nil {
			before = names
		}
		if len(names) != 2 || names["/accounts/{a}/things"] != before["/accounts/{a}/things"] || names["/zones/{z}/things"] != before["/zones/{z}/things"] {
			t.Errorf("with %s the names are %v, and they were %v", schema, names, before)
		}
	}
}
