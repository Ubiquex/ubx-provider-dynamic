package dynserver

import (
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"

	"github.com/ubiquex/ubx-provider-dynamic/internal/resourcemap"
	uschema "github.com/ubiquex/ubx-provider-dynamic/internal/schema"
)

// Some APIs make up a secret and say it once, in the answer to the create: "Store it
// securely, it cannot be retrieved again." ubx has no place for it yet, and a key without
// its secret is of no use to anybody. So there is no type for one (UBI-427).

// withoutIt has the types that are of use without the secret, and why.
var withoutIt = map[string]string{
	"cloudflare_artifact_namespace_repo":   "another token for it can be made at any time",
	"cloudflare_moq_relay":                 "another token for it can be made at any time",
	"cloudflare_oauth_client":              "a public client has no secret",
	"digitalocean_dedicated_inference":     "another token for it can be made at any time",
	"digitalocean_harness_runtime_trigger": "one that goes by the clock has no secret",
	"github_organization_project_item":     "it opens the repository of the issue for five minutes, and the item is something else",
	"github_user_project_item":             "it opens the repository of the issue for five minutes, and the item is something else",
}

// shownOnce is the path of a secret that only the answer to the create has, or "". The
// one that the user writes isn't one: ubx knows it.
//
// Two things say it. The answer to the read has no property with this name. Or it has one,
// because the two share a schema, and its text says when there is a value in it.
func shownOnce(res resourcemap.Resource) string {
	if withoutIt[res.TypeName] != "" {
		return ""
	}
	_, made := resourcemap.ResponseSchema(res.CreateOperation)
	_, shown := resourcemap.ResponseSchema(res.ReadOperation)
	sent := resourcemap.RequestBodySchema(res.CreateOperation)
	secret := func(p *openapi3.SchemaRef, path []string) bool {
		last := path[len(path)-1]
		return uschema.Secret(p) || uschema.SoundsSecret(append([]string{res.TypeName}, path...)...) || last == "key" && isKeyName(res.TypeName)
	}
	type property struct {
		name   string
		object bool // the token in a request can be how long the one in the answer lasts
	}
	var writes map[property]bool // what the request has, made when it is needed
	written := func(name string, p *openapi3.SchemaRef) bool {
		if writes == nil {
			writes = map[property]bool{}
			eachIn(sent, nil, 6, func(path []string, p *openapi3.SchemaRef) bool {
				is := property{path[len(path)-1], len(ofOne(p.Value)) > 0}
				writes[is] = writes[is] || !uschema.ReadOnly(p)
				return false
			})
		}
		return writes[property{name, len(ofOne(p.Value)) > 0}]
	}
	if found := eachIn(shown, nil, 3, func(path []string, p *openapi3.SchemaRef) bool {
		return onlyThen.MatchString(p.Value.Description) && secret(p, path) && !written(path[len(path)-1], p)
	}); found != "" || made == shown {
		return found
	}
	reads := map[string]bool{}
	eachIn(shown, nil, 6, func(path []string, _ *openapi3.SchemaRef) bool {
		reads[path[len(path)-1]] = true
		return false
	})
	return eachIn(made, nil, 6, func(path []string, p *openapi3.SchemaRef) bool {
		name := path[len(path)-1]
		is := uschema.Said(p.Value)
		return !reads[name] && is != nil && is.Type.Is("string") && (secret(p, path) || onlyThen.MatchString(p.Value.Description)) && !written(name, p)
	})
}

// onlyThen is a text that says that there is a value only after the create: "Only returned
// upon creation", "Will be set only during creation", "Only provided in
// CreateServiceAccountKey responses".
var onlyThen = regexp.MustCompile(`(?i)\b(only|once)\b[^.]{0,60}\b(creation|creating|create|was created|(?-i:Create[A-Z]\w*))\b`)

func isKeyName(typeName string) bool {
	return strings.HasSuffix(typeName, "_key") || strings.HasSuffix(typeName, "_token")
}

// eachIn goes through the properties of an answer and of what is in them until f says yes,
// and has the path of that one. What is there nearer to the top comes first.
func eachIn(s *openapi3.Schema, at []string, deep int, f func([]string, *openapi3.SchemaRef) bool) string {
	if s == nil {
		return ""
	}
	props := ofOne(s)
	names := slices.Sorted(maps.Keys(props))
	for _, name := range names {
		if p := props[name]; p != nil && p.Value != nil && f(append(slices.Clip(at), uschema.ToSnakeCase(name)), p) {
			return strings.Join(append(slices.Clip(at), name), ".")
		}
	}
	if deep <= 1 {
		return ""
	}
	for _, name := range names {
		if p := props[name]; p != nil && p.Value != nil {
			if found := eachIn(p.Value, append(slices.Clip(at), name), deep-1, f); found != "" {
				return found
			}
		}
	}
	return ""
}
