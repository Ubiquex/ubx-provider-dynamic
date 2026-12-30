package dynserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/ubiquex/ubx-provider-dynamic/internal/resourcemap"
	"github.com/ubiquex/ubx-provider-dynamic/internal/restexec"
)

// A repository at GitHub is read at /repos/{owner}/{repo} and has two creates:
// one for the account of the login and one for an organization. Which one is
// meant follows from the owner, and nothing in the spec says so. So this is a
// rule for one type:
// https://docs.github.com/en/rest/repos/repos#create-an-organization-repository
const (
	ownRepository = "/user/repos"
	orgRepository = "/orgs/{org}/repos"
	repository    = "/repos/{owner}/{repo}"
)

// byOwner finds the other create of a repository.
func (rt *ResourceType) byOwner(doc *openapi3.T) {
	item := doc.Paths.Find(orgRepository)
	if rt.CreatePath != ownRepository || rt.ReadPath != repository || item == nil || item.Post == nil {
		return
	}
	body := resourcemap.RequestBodySchema(item.Post)
	rt.inOrg = &write{method: http.MethodPost, op: item.Post, media: mediaOf(item.Post), takes: rt.namesIn(body)}
	complete(rt.inOrg.takes, rt.Names)
	_, answer := resourcemap.ResponseSchema(item.Post)
	rt.places[item.Post] = place{thing: shows(propertiesOf(answer), propertiesOf(rt.shown), propertiesOf(body))}
}

// owned is the create that the owner of a new repository asks for, and its
// path. It only reads.
func (rt *ResourceType) owned(ctx context.Context, planned tftypes.Value) (*write, string, error) {
	owners, err := extractStringAttrs(planned, []string{"owner"}, rt.PathParamAttr)
	owner := owners["owner"]
	if err != nil || owner == "" {
		return nil, "", errors.New("a repository needs an owner: an organization, or the account of the login. Nothing was sent")
	}
	ask := func(template string, params map[string]string) (map[string]any, error) {
		path, err := restexec.BuildPath(template, params)
		if err != nil {
			return nil, err
		}
		_, body, _, err := rt.ask(ctx, nil, restexec.Call{Method: http.MethodGet, Path: path})
		m, _ := body.(map[string]any)
		return m, err
	}
	account, err := ask("/users/{username}", map[string]string{"username": owner})
	switch {
	case restexec.IsNotFound(err):
		return nil, "", fmt.Errorf("GitHub has no account and no organization %s. Nothing was sent", owner)
	case err != nil:
		return nil, "", fmt.Errorf("the read that says who %s is failed. Nothing was sent. %w", owner, err)
	case account["type"] == "Organization":
		path, err := restexec.BuildPath(orgRepository, map[string]string{"org": owner})
		return rt.inOrg, path, err
	}
	login, err := ask("/user", nil)
	if err != nil {
		return nil, "", fmt.Errorf("%s is no organization, and the read that says whose login this is failed. Nothing was sent. %w", owner, err)
	}
	if name, _ := login["login"].(string); !strings.EqualFold(name, owner) {
		return nil, "", fmt.Errorf("the owner is to be %s, and the login is one of %s. A login can only make repositories in its own account and in an organization. Nothing was sent", owner, name)
	}
	return rt.Create, ownRepository, nil
}
