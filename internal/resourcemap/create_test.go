package resourcemap

import (
	"fmt"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
)

// spec makes a document of lines such as "POST /things thing", which is a
// method, a path and the name of the schema that the operation answers with. A
// name with ? in front is one of an answer that the schema doesn't name, "-" is
// no answer, and a fourth word is the ID of the operation. many is the only one
// without an id.
func spec(t *testing.T, lines ...string) *openapi3.T {
	t.Helper()
	doc := &openapi3.T{OpenAPI: "3.0.3", Info: &openapi3.Info{Title: "t", Version: "1"}, Paths: openapi3.NewPaths()}
	for _, line := range lines {
		f := strings.Fields(line)
		item := doc.Paths.Value(f[1])
		if item == nil {
			item = &openapi3.PathItem{}
			doc.Paths.Set(f[1], item)
		}
		o := &openapi3.Operation{Responses: openapi3.NewResponses()}
		if len(f) > 3 {
			o.OperationID = f[3]
		}
		inline, isInline := strings.CutPrefix(f[2], "?")
		switch {
		case isInline:
			o.Responses = responses200(openapi3.NewSchemaRef("", openapi3.NewObjectSchema().WithProperty(inline, openapi3.NewStringSchema())))
		case f[2] != "-":
			has := "id"
			if f[2] == "many" {
				has = "count"
			}
			o.Responses = responses200(openapi3.NewSchemaRef("#/components/schemas/"+f[2], openapi3.NewObjectSchema().WithProperty(has, openapi3.NewStringSchema())))
		}
		item.SetOperation(f[0], o)
	}
	return doc
}

// made is the create of the one type that is read at a path.
func made(t *testing.T, doc *openapi3.T, read string) string {
	t.Helper()
	all, _, err := Discover(doc, "x")
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range all {
		if r.ReadPath == read {
			return r.CreateMethod + " " + r.CreatePath
		}
	}
	return ""
}

// TestWhatCreates has the rule of create.go, one line of it after another, with
// operations of the real specs.
func TestWhatCreates(t *testing.T) {
	for _, c := range []struct {
		name  string
		ops   []string // the first one is the read
		wants string
	}{
		{"the POST to the collection, and none with a shorter path that answers the same", []string{
			"GET /accounts/{account_id}/load_balancers/pools/{pool_id} pool", "PUT /accounts/{account_id}/load_balancers/pools/{pool_id} pool",
			"POST /accounts/{account_id}/load_balancers/pools pool", "POST /user/load_balancers/pools pool"}, "POST /accounts/{account_id}/load_balancers/pools"},
		{"one that makes one, where the collection makes many", []string{
			"GET /zones/{zone_id}/operations/{operation_id} one", "POST /zones/{zone_id}/operations many", "POST /zones/{zone_id}/operations/item one"}, "POST /zones/{zone_id}/operations/item"},
		{"the POST to the collection that answers with the same under another name, and not a word below it", []string{
			"GET /rules/{id} rule", "POST /rules newRule", "POST /rules/structured rule"}, "POST /rules"},
		{"create is a word of the path, and a POST to the thing changes it", []string{
			"GET /events/queries/{query_id} ?query", "POST /events/queries/{query_id} ?query", "POST /events/queries/create ?query"}, "POST /events/queries/create"},
		{"the POST to the collection with an answer of its own, and not a clone", []string{
			"GET /roles/{role_id} RoleResponse", "POST /roles RoleCreateResponse", "POST /roles/{role_id}/clone RoleResponse"}, "POST /roles"},
		{"the POST to the collection with an answer of its own, and not the PUT that changes", []string{
			"GET /gateway/lists/{list_id} list", "PUT /gateway/lists/{list_id} list", "POST /gateway/lists listWithItems"}, "POST /gateway/lists"},
		{"the POST of a POST and a PUT to the thing itself", []string{
			"GET /tags/hosts/{host_name} HostTags", "PUT /tags/hosts/{host_name} HostTags", "POST /tags/hosts/{host_name} HostTags"}, "POST /tags/hosts/{host_name}"},
		{"the PUT to the thing itself, and not one to another thing", []string{
			"GET /orgs/{org}/teams/{team_slug}/memberships/{username} membership", "PUT /orgs/{org}/teams/{team_slug}/memberships/{username} membership",
			"PUT /teams/{team_id}/memberships/{username} membership"}, "PUT /orgs/{org}/teams/{team_slug}/memberships/{username}"},
		{"a PUT to the thing itself and a POST that is something else", []string{
			"GET /databases/{name} database", "PUT /databases/{name} database", "POST /databases/{name} upgrade"}, "PUT /databases/{name}"},
		{"a PUT that answers with nothing and is called a create", []string{
			"GET /orgs/{org}/secrets/{secret_name} secret", "PUT /orgs/{org}/secrets/{secret_name} - actions/create-or-update-org-secret"}, "PUT /orgs/{org}/secrets/{secret_name}"},
		{"no PUT that answers with nothing and isn't", []string{
			"GET /orgs/{org}/secrets/{secret_name} secret", "PUT /orgs/{org}/secrets/{secret_name} - actions/hide-org-secret"}, ""},
		{"the POST of a POST and a PUT to the collection", []string{
			"GET /mnm/rules/{rule_id} rule", "PUT /mnm/rules rule", "POST /mnm/rules rule"}, "POST /mnm/rules"},
		{"a PUT to the collection if there is nothing else", []string{
			"GET /cost/budget/{budget_id} budget", "PUT /cost/budget budget"}, "PUT /cost/budget"},
		{"a collection of the same name elsewhere, and no pin", []string{
			"GET /repos/{owner}/{repo}/issues/comments/{comment_id} comment", "PUT /repos/{owner}/{repo}/issues/comments/{comment_id}/pin comment",
			"POST /repos/{owner}/{repo}/issues/{issue_number}/comments comment"}, "POST /repos/{owner}/{repo}/issues/{issue_number}/comments"},
		{"the one of two that asks for the least", []string{
			"GET /repos/{owner}/{repo} repository", "POST /orgs/{org}/repos repository", "POST /user/repos repository", "POST /repos/{owner}/{repo}/forks repository"}, "POST /user/repos"},
		{"nothing elsewhere if the answer has no name", []string{
			"GET /accounts/{account_id}/images/{image_id} ?result", "POST /zones/{zone_id}/images ?result"}, ""},
		{"no restore", []string{
			"GET /packages/{name} package", "POST /packages/{name}/restore package packages/restore-package"}, ""},
		{"a word that is written in two ways", []string{
			"GET /components/{name}/APIKeys/{keyId} key", "POST /components/{name}/ApiKeys key"}, "POST /components/{name}/ApiKeys"},
		{"a path that is nothing but a parameter", []string{"GET /{resourceId} thing", "POST /things thing"}, ""},
	} {
		if got := made(t, spec(t, c.ops...), strings.Fields(c.ops[0])[1]); got != c.wants {
			t.Errorf("%s: %q, and not %q", c.name, got, c.wants)
		}
	}
}

// TestSameAtEveryStart asks a hundred times. The operations of a path are fields
// that went through a Go map once, and the choice between two of them was
// another one at each start.
func TestSameAtEveryStart(t *testing.T) {
	doc := spec(t, "GET /a/{id} a", "POST /a/{id} a", "PUT /a/{id} a", "GET /b/{id} b", "POST /b b", "PUT /b b",
		"GET /c/{id} c", "POST /x/{x}/c c", "POST /y/{y}/c c", "PUT /c/{id}/z c", "GET /d/{id} ?d", "PUT /d ?d", "POST /d ?d", "GET /e/{id} c", "POST /e c")
	first := ""
	for i := range 100 {
		all, notes, err := Discover(doc, "x")
		if err != nil {
			t.Fatal(err)
		}
		got := fmt.Sprint(notes)
		for _, r := range all {
			got += fmt.Sprintln(r.TypeName, r.ReadPath, r.CreateMethod, r.CreatePath, r.UpdateMethod)
		}
		if i == 0 {
			first = got
		} else if got != first {
			t.Fatalf("start %d is another one:\n%s\nand not\n%s", i, got, first)
		}
	}
}
