package dynserver

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"

	"github.com/ubiquex/ubx-provider-dynamic/internal/discoverydoc"
	"github.com/ubiquex/ubx-provider-dynamic/internal/resourcemap"
	uschema "github.com/ubiquex/ubx-provider-dynamic/internal/schema"
)

// NotOffered says why a type can't be offered, or "". ubx makes a thing, sees
// that it is still as it was, and takes it away. Without a delete it would say
// that something is gone which is still there. And what the API wants for one of
// the three has to be something that ubx or the user can know.
//
// These are rules and no list of types: a spec that says more later brings the
// type back.
func NotOffered(doc *openapi3.T, res resourcemap.Resource) string {
	ops := []struct {
		name, path string
		op         *openapi3.Operation
	}{{"create", res.CreatePath, res.CreateOperation}, {"read", res.ReadPath, res.ReadOperation}, {"delete", res.ReadPath, res.DeleteOperation}}
	var lacks []string
	for _, o := range ops {
		if o.op == nil {
			lacks = append(lacks, o.name)
		}
	}
	if len(lacks) > 0 {
		return fmt.Sprintf("the API has no way to %s it", strings.Join(lacks, " or "))
	}
	if discoverydoc.OwnOf(res.ReadOperation).Policy != nil {
		return "" // it has a code of its own, in member.go
	}
	if own := discoverydoc.OwnOf(res.ReadOperation); own.Method != "" {
		return fmt.Sprintf("the API reads it with a %s to %s, and a read is only a GET here", own.Method, own.Path)
	}
	if at := discoverydoc.OwnOf(res.CreateOperation).Secret; at != "" {
		return fmt.Sprintf("the answer to the create has %s beside it, which nobody can ask for later, and ubx would lose it", at)
	}
	if at := shownOnce(res); at != "" {
		return fmt.Sprintf("%s is only in the answer to the create. No read shows it, and ubx would lose it", at)
	}
	for _, o := range ops {
		item := doc.Paths.Find(o.path)
		if item == nil {
			continue
		}
		wants := needsIn(doc, item, o.op)
		if len(wants.open) > 0 {
			return fmt.Sprintf("the API requires the query parameter %s to %s it, and the spec doesn't say which value is meant", strings.Join(wants.open, ", "), o.name)
		}
		if len(wants.body) > 0 {
			return fmt.Sprintf("the API requires a body with %s to %s it, and nobody can know what is meant", strings.Join(wants.body, ", "), o.name)
		}
	}
	if media := notJSON(res.CreateOperation); media != "" {
		return fmt.Sprintf("the API takes %s to create it, and no JSON", media)
	}
	if resourcemap.TakesList(res.CreateOperation) && res.CreateMethod == "PUT" {
		return "the API takes a list of them, which replaces all that are there"
	}
	if manyAtOnce(res.CreateOperation) {
		return "the API takes a list to create it, and doesn't answer with a list of what it made"
	}
	if name := listOfThem(res); name != "" {
		return fmt.Sprintf("the API takes a list of them in %s to create it, and not one", name)
	}
	if body := resourcemap.RequestBodySchema(res.CreateOperation); body != nil && len(propertiesOf(body)) == 0 && len(body.OneOf)+len(body.AnyOf) > 0 {
		return "the spec leaves open what the create takes: it can be an object or something else"
	}
	// A name is something that the user knows. An ID or a key is what the API makes up.
	if who, _ := whoGives(doc, res); who == unsaid && (isID(wordsOf(res.PathParams[len(res.PathParams)-1])) || isKey(res)) {
		return "the API gives it an ID when it is created, and the spec doesn't say where the answer has it"
	}
	return ""
}

func isKey(res resourcemap.Resource) bool {
	last := wordsOf(res.PathParams[len(res.PathParams)-1])
	return last[len(last)-1] == "key"
}

// notJSON is what an operation takes if that can't be JSON, or "".
func notJSON(op *openapi3.Operation) string {
	if op.RequestBody == nil || op.RequestBody.Value == nil {
		return ""
	}
	takes := slices.Sorted(maps.Keys(op.RequestBody.Value.Content))
	if slices.ContainsFunc(takes, func(media string) bool { return strings.Contains(media, "json") || media == "*/*" }) {
		return ""
	}
	return strings.Join(takes, " or ")
}

// manyAtOnce is that a create takes a list, and that a list of one doesn't have
// one thing as its answer.
func manyAtOnce(op *openapi3.Operation) bool {
	if !resourcemap.TakesList(op) {
		return false
	}
	_, answer := resourcemap.ResponseSchema(op)
	for _, name := range wrapper(answer, resourcemap.RequestBodySchema(op)) {
		answer = propertiesOf(answer)[name].Value
	}
	list := uschema.Said(answer)
	return list == nil || !list.Type.Is("array") || len(ofOne(list)) == 0
}

// listOfThem is the property of a create that has a list of things where a read
// shows one, or "". Datadog creates or changes every quota in it, also one that
// is there already.
func listOfThem(res resourcemap.Resource) string {
	_, shown := resourcemap.ResponseSchema(res.ReadOperation)
	takes := propertiesOf(resourcemap.RequestBodySchema(res.CreateOperation))
	for name, p := range takes {
		one := propertiesOf(shown)[name]
		if len(takes) == 1 && one != nil && uschema.Said(p.Value).Type.Is("array") && len(propertiesOf(one.Value)) > 0 {
			return name
		}
	}
	return ""
}
