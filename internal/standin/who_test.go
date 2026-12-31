package standin

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ubiquex/ubx-provider-dynamic/internal/published"
)

func readMember(t *testing.T, provider, member string) *Spec {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(published.Dir(t, provider), "members", member+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		RawSpec json.RawMessage `json:"raw_spec"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	spec, err := Read(m.RawSpec)
	if err != nil {
		t.Fatal(err)
	}
	return spec
}

// notTheAddress are the examples in GitHub's spec whose url doesn't end in the
// value for the last parameter of the path that the thing is read at.
var notTheAddress = map[string]string{
	"/orgs/{org}/teams/{team_slug}":                                      "the url of a team has its number, https://api.github.com/teams/1",
	"/repos/{owner}/{repo}/dismissal-requests/dependabot/{alert_number}": "the url is the one of the alert",
	"/repos/{owner}/{repo}/git/ref/{ref}":                                "the url ends in heads/featureA, and the ref is refs/heads/featureA",
	"/repos/{owner}/{repo}/issues/{issue_number}/assignees/{assignee}":   "the answer is the issue",
	"/repos/{owner}/{repo}/pages/builds/{build_id}":                      "the url ends in latest",
	"/repos/{owner}/{repo}/pulls/comments/{comment_id}":                  "the example has 10 as the id and 1 in the url",
	"/repos/{owner}/{repo}/releases/tags/{tag}":                          "the url has the number of the release",
	"/repos/{owner}/{repo}":                                              "the name isn't the id. TestWhoGivesTheID has it",
}

// GitHub's spec has a real answer for most of its creates, and the answer has
// the url that the new thing is read at. So the value that the rule finds has
// to be the last part of that url. An issue has 1 as its id and 1347 as its
// number, and its url ends in 1347.
func TestIDsOfGitHub(t *testing.T) {
	s := readMember(t, "github", "github")
	compared := 0
	for _, r := range s.routes {
		create := r.ops["POST"]
		if create == nil {
			continue
		}
		for _, h := range s.makes(create) {
			for _, code := range []string{"200", "201", "202"} {
				content := asMap(s.follow(asMap(create.raw["responses"])[code])["content"])
				for name, e := range asMap(asMap(content["application/json"])["examples"]) {
					answer := asMap(s.follow(e)["value"])
					url := text(answer["url"])
					if url == "" || notTheAddress[h.route.template] != "" {
						continue
					}
					path := s.whereID(create.answer, s.place(create.answer, s.bodyOf(create)), h.route)
					got, want := fmt.Sprint(valueAt(answer, path)), url[strings.LastIndex(url, "/")+1:]
					if got != want {
						t.Errorf("POST %s, example %s: %v is %s, and the url is %s", r.template, name, path, got, url)
					}
					compared++
				}
			}
		}
	}
	if compared < 30 {
		t.Errorf("only %d examples were compared", compared)
	}
}

// The rule against single things that were looked up. Where it says so, the
// value is in an example in the spec itself. The rest is from the page.
func TestWhoGivesTheID(t *testing.T) {
	for _, c := range []struct {
		provider, member, method, create, read string
		giver                                  Giver
		at                                     string // where the answer has it
	}{
		// The example answer has "id": 12345678 and the url
		// https://api.github.com/repos/octocat/Hello-World/hooks/12345678.
		{"github", "github", "POST", "/repos/{owner}/{repo}/hooks", "/repos/{owner}/{repo}/hooks/{hook_id}", ByAPI, "id"},
		// "number": 1347, "id": 1 and the url .../issues/1347.
		{"github", "github", "POST", "/repos/{owner}/{repo}/issues", "/repos/{owner}/{repo}/issues/{issue_number}", ByAPI, "number"},
		// "name": "bug" is in the example of the request too, and the url is
		// .../labels/bug.
		{"github", "github", "POST", "/repos/{owner}/{repo}/labels", "/repos/{owner}/{repo}/labels/{name}", ByBody, "name"},
		// "id": 3 and "key_id": "3262EFF25BA0D270", and the parameter is a
		// number: https://docs.github.com/rest/users/gpg-keys#get-a-gpg-key-for-the-authenticated-user
		{"github", "github", "POST", "/user/gpg_keys", "/user/gpg_keys/{gpg_key_id}", ByAPI, "id"},
		// The item has an ID, and so has the issue in it.
		{"github", "github", "POST", "/orgs/{org}/projectsV2/{project_number}/items", "/orgs/{org}/projectsV2/{project_number}/items/{item_id}", ByAPI, "id"},
		// The name of a secret is only in the path of its PUT:
		// https://docs.github.com/rest/actions/secrets#create-or-update-a-repository-secret
		{"github", "github", "PUT", "/repos/{owner}/{repo}/actions/secrets/{secret_name}", "/repos/{owner}/{repo}/actions/secrets/{secret_name}", ByAddress, "name"},

		// The example answer is {"tag": {"name": "extra-awesome", ...}}, and
		// the request is {"name": "extra-awesome"}.
		{"digitalocean", "digitalocean", "POST", "/v2/tags", "/v2/tags/{tag_id}", ByBody, "tag.name"},

		// The example of the GET has "version": 2 in data.attributes, and a
		// uuid as the id.
		{"datadog", "datadog_v2", "POST", "/api/v2/llm-obs/v1/prompts/{prompt_id}/versions", "/api/v2/llm-obs/v1/prompts/{prompt_id}/versions/{version}", ByAPI, "data.attributes.version"},

		// "Create Zone" answers {"result": {"id": "023e105f4ecef8ad9ca31a8372d0c353", ...}}:
		// https://developers.cloudflare.com/api/resources/zones/methods/create/
		{"cloudflare", "cloudflare", "POST", "/zones", "/zones/{zone_id}", ByAPI, "result.id"},

		// What is shared has a resource_id, which the request has, and the share
		// of it an id. The answer has to have both.
		{"cloudflare", "cloudflare", "POST", "/accounts/{account_id}/shares/{share_id}/resources", "/accounts/{account_id}/shares/{share_id}/resources/{share_resource_id}", ByAPI, "result.id"},

		// "name must be unique within a namespace", and the client gives it:
		// https://kubernetes.io/docs/concepts/overview/working-with-objects/names/
		{"kubernetes", "kubernetes", "POST", "/api/v1/namespaces/{namespace}/configmaps", "/api/v1/namespaces/{namespace}/configmaps/{name}", ByBody, "metadata.name"},
	} {
		t.Run(c.read, func(t *testing.T) {
			s := readMember(t, c.provider, c.member)
			from, item := s.route(c.create), s.route(c.read)
			if from == nil || from.ops[c.method] == nil || item == nil {
				t.Fatal("the spec has no such operation")
			}
			o := from.ops[c.method]
			if got := s.identify(item, o).giver; got != c.giver {
				t.Errorf("the rule says %s, and it is %s", got, c.giver)
			}
			var path []string
			for _, answer := range []any{o.answer, item.ops["GET"].answer} {
				if path == nil {
					path = s.whereID(answer, s.place(answer, s.bodyOf(o)), item)
				}
			}
			if got := strings.Join(path, "."); got != c.at {
				t.Errorf("the rule finds the ID at %s, and it is at %s", got, c.at)
			}
		})
	}
}

// DigitalOcean's spec says in words of OpenAPI where one ID is:
//
//	links: sshKeys_get_by_id:
//	  parameters: ssh_key_identifier: $response.body#/ssh_key/id
func TestLinksOfDigitalOcean(t *testing.T) {
	s := readMember(t, "digitalocean", "digitalocean")
	create, item := s.route("/v2/account/keys").ops["POST"], s.route("/v2/account/keys/{ssh_key_identifier}")
	link := asMap(asMap(asMap(s.doc["components"])["links"])["sshKeys_get_by_id"])
	want := text(asMap(link["parameters"])["ssh_key_identifier"])
	if want == "" {
		t.Fatal("the spec has no such link any more")
	}
	path := s.whereID(create.answer, s.place(create.answer, s.bodyOf(create)), item)
	if got := "$response.body#/" + strings.Join(path, "/"); got != want {
		t.Errorf("the rule finds %s, and the link says %s", got, want)
	}
}
