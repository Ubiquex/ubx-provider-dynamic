package dynserver

import (
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
)

// crud is an API with a create at in and the other operations at in/{last}.
func crud(in, last, change, takes, shows string) string {
	content := func(s string) string { return `"content": {"application/json": {"schema": ` + s + `}}` }
	params := func(path string) string {
		var out []string
		for _, part := range strings.Split(path, "/") {
			if strings.HasPrefix(part, "{") {
				out = append(out, `{"name": "`+strings.Trim(part, "{}")+`", "in": "path", "required": true, "schema": {"type": "string"}}`)
			}
		}
		return `"parameters": [` + strings.Join(out, ", ") + `]`
	}
	ok := `"responses": {"200": {"description": "", ` + content(shows) + `}}`
	at := in + "/{" + last + "}"
	return `{"openapi": "3.0.0", "info": {"title": "t", "version": "1"}, "paths": {
	 "` + in + `": {` + params(in) + `, "post": {"requestBody": {` + content(takes) + `}, ` + ok + `}},
	 "` + at + `": {` + params(at) + `, "get": {` + ok + `}, "` + change + `": {"requestBody": {` + content(takes) + `}, ` + ok + `}, "delete": {"responses": {"204": {"description": ""}}}}}}`
}

func attribute(attrs []*tfprotov6.SchemaAttribute, path ...string) *tfprotov6.SchemaAttribute {
	i := slices.IndexFunc(attrs, func(a *tfprotov6.SchemaAttribute) bool { return a.Name == path[0] })
	if i < 0 {
		return nil
	}
	if len(path) == 1 {
		return attrs[i]
	}
	return attribute(attrs[i].NestedType.Attributes, path[1:]...)
}

const metadata = `{"type": "object", "properties": {"labels": {"type": "object", "additionalProperties": {"type": "string"}},
	"name": {"type": "string", "description": "Name must be unique. Cannot be updated."}, "namespace": {"type": "string", "description": "Cannot be updated."}}}`

// The name of a deployment is in its metadata, and so is the namespace that it is
// in. Its pods have a metadata of their own, and need no name.
func TestTheNameInTheMetadata(t *testing.T) {
	deployment := thing(`"metadata": ` + metadata + `, "spec": ` + thing(`"size": {"type": "integer"}, "template": `+thing(`"metadata": `+metadata)))
	x := newAPI(t, crud("/namespaces/{namespace}/deployments", "name", "patch", deployment, deployment))
	attrs := x.rt.Schema.Block.Attributes
	if len(attrs) != 2 {
		t.Errorf("there are %d attributes at the top, want metadata and spec", len(attrs))
	}
	for path, required := range map[string]bool{"metadata": true, "metadata.name": true, "metadata.namespace": true, "metadata.labels": false, "spec": false, "spec.template.metadata": false, "spec.template.metadata.name": false} {
		if a := attribute(attrs, strings.Split(path, ".")...); a.Required != required {
			t.Errorf("%s is required: %v", path, a.Required)
		}
	}
	equal(t, "what identifies it", x.rt.IdentityAttrs(), []string{"metadata.namespace", "metadata.name"})
	equal(t, "the address", x.rt.Address(), []string{"metadata.namespace", "metadata.name"})

	x.answers(200, `{"metadata": {"name": "a", "namespace": "n"}, "spec": {"size": 1}}`)
	state := x.must(nil, object{"metadata": object{"name": "a", "namespace": "n"}, "spec": object{"size": 1}})
	x.was(request{"POST", "/namespaces/n/deployments", `{"metadata": {"name": "a", "namespace": "n"}, "spec": {"size": 1}}`})
	x.answers(200, `{"metadata": {"name": "a", "namespace": "n"}, "spec": {"size": 1}}`)
	equal(t, "ubx finds it with the metadata", x.read(object{"metadata": state["metadata"]}), state)
	x.was(request{"GET", "/namespaces/n/deployments/a", ""})

	x.answers(200, `{"metadata": {"name": "a", "namespace": "n"}, "spec": {"size": 2}}`)
	x.must(state, x.with(state, object{"spec": object{"size": 2}}))
	x.was(request{"PATCH", "/namespaces/n/deployments/a", `{"spec": {"size": 2}}`})
	x.answers(200, `{}`)
	for _, other := range []object{{"name": "b", "namespace": "n"}, {"name": "a", "namespace": "m"}} {
		if _, refused := x.apply(state, x.with(state, object{"metadata": other})); !strings.Contains(refused, "only in the create") {
			t.Errorf("a change to %v says %q", other, refused)
		}
	}
	x.was()
	x.answers(200, `{}`).must(state, nil)
	x.was(request{"DELETE", "/namespaces/n/deployments/a", ""})
}

// A new name in a change is what the thing is called after it. The request goes
// to the old address, and every one after it to the new one.
func TestANewName(t *testing.T) {
	repo := `{"type": "object", "required": ["name"], "properties": {"name": {"type": "string"}, ` + hasSize + `}}`
	x := newAPI(t, crud("/o/{org}/repos", "repo", "patch", repo, repo))
	if attribute(x.rt.Schema.Block.Attributes, "repo") != nil {
		t.Error("a repository has a repo and a name")
	}
	was := object{"org": "o", "name": "a", "size": 1}
	x.answers(200, `{"name": "b", "size": 1}`)
	state := x.must(was, object{"org": "o", "name": "b", "size": 1})
	x.was(request{"PATCH", "/o/o/repos/a", `{"name": "b"}`})
	equal(t, "the state", state, object{"org": "o", "name": "b", "size": 1})
	x.answers(200, `{"name": "b", "size": 1}`).read(state)
	x.was(request{"GET", "/o/o/repos/b", ""})

	// Somebody else renamed it, and the API still knows the old address.
	x.answers(200, `{"name": "c", "size": 1}`)
	equal(t, "a read", x.read(state)["name"], "c")
}

// An ID in the body of a change is the one that the thing has, and no new one.
// The API can leave it out of its answers, and ubx knows it all the same.
func TestAnIDInTheData(t *testing.T) {
	body := func(in string) string {
		return `{"type": "object", "required": ["data"], "properties": {"data": {"type": "object", "required": ["id"], "properties": {` + in + `"attributes": ` + thing(hasSize) + `}}}}`
	}
	for _, param := range []string{"metric_id", "metric_name"} {
		x := newAPI(t, crud("/metrics", param, "patch", body(`"id": {"type": "string"}, `), body(`"id": {"type": "string"}, `)))
		made := object{"data": object{"id": "a", "attributes": object{"size": 1}}}
		x.answers(200, `{"data": {"attributes": {"size": 1}}}`)
		state := x.must(nil, made)
		equal(t, "the state", state, made)
		x.was(request{"POST", "/metrics", `{"data": {"id": "a", "attributes": {"size": 1}}}`})
		x.answers(200, `{"data": {"attributes": {"size": 1}}}`)
		equal(t, "a read", x.read(state), made)
		x.was(request{"GET", "/metrics/a", ""})
		x.answers(200, `{}`)
		equal(t, "a read that shows nothing", x.read(state)["data"].(map[string]any)["id"], "a")
		x.was(request{"GET", "/metrics/a", ""})
		x.answers(200, `{}`)
		if _, refused := x.apply(state, object{"data": object{"id": "b", "attributes": object{"size": 1}}}); !strings.Contains(refused, "only in the create") {
			t.Errorf("another ID says %q", refused)
		}
		x.was()
	}
}
