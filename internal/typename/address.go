// Package typename makes the names of types from their addresses, and keeps the
// ones that were given.
package typename

import (
	"regexp"
	"slices"
	"strings"
)

var (
	param   = regexp.MustCompile(`\{[^{}]*\}`)
	version = regexp.MustCompile(`^(v\d+(\.\d+)*((alpha|beta)\d*)?|unstable)$`)
	stable  = regexp.MustCompile(`^v\d+$`)
)

// Address is a path without the names of its parameters. Two paths that differ
// only in how a parameter is called are the same address. A path that is nothing
// but a parameter keeps its name, because there is nothing else to tell
// /{linkId} from /{roleAssignmentId}.
func Address(path string) string {
	if strings.Trim(param.ReplaceAllString(path, ""), "/") == "" {
		return path
	}
	return param.ReplaceAllString(strings.TrimSuffix(path, "/"), "{}")
}

// Version is the version of the API that is in a path, or "".
func Version(path string) string {
	is := version
	if hosted(path) {
		is = googleVersion
	}
	for s := range strings.SplitSeq(path, "/") {
		if is.MatchString(s) {
			return s
		}
	}
	return ""
}

// Family is what the names of all types of a provider begin with. The specs
// of Azure and Google come in many parts, and each has a longer name of its own.
func Family(provider string) string {
	for _, all := range []string{"azure", "google"} {
		if strings.HasPrefix(provider, all+"_") {
			return all
		}
	}
	return provider
}

// Names is what the thing at an address can be called, the shortest name first.
// They are the fixed words of the address in the singular, without the version
// and without the place it is in. The names after the first say the place, the
// version, and both. Nothing in them is from the name of a schema.
func Names(provider, address string) []string {
	provider = Family(provider)
	if hosted(address) {
		return googleNames(address)
	}
	if provider == "azure" {
		if names := official(address); names != nil {
			return names
		}
	}
	var segments []string
	for i, s := range strings.Split(strings.Trim(address, "/"), "/") {
		if !version.MatchString(s) && (i > 0 || s != "api") {
			segments = append(segments, s)
		}
	}
	var ver []string
	if v := Version(address); v != "" {
		ver = []string{v}
	}
	where, rest := place(segments)
	var words []string
	for i, s := range rest {
		followed := i+1 < len(rest) && !strings.Contains(rest[i+1], "{")
		if strings.Contains(s, "{") || followed && empty[s] {
			continue
		}
		next := split(s)
		for i, w := range next {
			if whole := written[provider][w]; whole != "" {
				next[i] = whole
			}
		}
		if !followed || !slices.Contains(areas[provider], s) {
			next = singular(next)
		}
		words = join(words, next)
	}
	if len(words) == 0 {
		words, where = where, nil
	}
	if len(words) == 0 {
		words = singular(split(strings.TrimSuffix(strings.Trim(address, "/{}"), "Id")))
	}
	var out []string
	for _, parts := range [][][]string{{words}, {where, words}, {ver, words}, {ver, where, words}} {
		name := []string{provider}
		for _, p := range parts {
			name = join(name, p)
		}
		if n := strings.Join(name, "_"); !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out
}

// empty has the segments that add nothing in the middle of an address:
// logs/config/indexes are the indexes of the logs.
var empty = map[string]bool{"config": true, "configs": true, "configuration": true, "settings": true}

// areas has the parts of an API that people know by a name in the plural.
var areas = map[string][]string{
	"cloudflare":   {"pages", "workers"},
	"datadog":      {"logs", "synthetics"},
	"digitalocean": {"spaces"},
	"github":       {"actions", "agents", "codespaces"},
}

// written has the words that an API shortens and nobody else does.
var written = map[string]map[string]string{
	"cloudflare": {"vuln": "vulnerability", "zt": "zero_trust"},
	"github":     {"org": "organization", "pull": "pull_request", "pulls": "pull_requests", "repo": "repository", "repos": "repositories"},
}

// place takes the beginning of an address that says where a thing is, and not
// what it is, such as /accounts/{} and /repos/{}/{}.
func place(segments []string) (where, rest []string) {
	for _, p := range places {
		if len(segments) > len(p.address) && slices.Equal(segments[:len(p.address)], p.address) {
			return []string{p.name}, segments[len(p.address):]
		}
	}
	return nil, segments
}

var places = []struct {
	name    string
	address []string
}{
	{"repository", []string{"repos", "{}", "{}"}},
	{"organization", []string{"orgs", "{}"}},
	{"organization", []string{"organizations", "{}"}},
	{"enterprise", []string{"enterprises", "{}"}},
	{"user", []string{"users", "{}"}},
	{"user", []string{"user"}},
	{"account", []string{"accounts", "{}"}},
	{"zone", []string{"zones", "{}"}},
}

// official has the names for an address of Azure with a type in it. The type is
// what is behind the last providers/, and what is in front of it is the place.
func official(address string) []string {
	const mark = "/providers/"
	i := strings.LastIndex(strings.ToLower(address), mark)
	if i < 0 {
		return nil
	}
	segments := strings.Split(address[i+len(mark):], "/")
	if len(segments) < 2 || !strings.Contains(segments[0], ".") || strings.Contains(segments[0], "{") {
		return nil
	}
	namespace := segments[0]
	if own := "microsoft."; strings.HasPrefix(strings.ToLower(namespace), own) {
		namespace = namespace[len(own):]
	}
	// The namespace of a partner is the company and its product, and people know
	// the company: Nginx.NginxPlus.
	company, _, _ := strings.Cut(namespace, ".")
	service := split(company)
	var words []string
	for i, s := range segments[1:] {
		// A type and its name take turns. A name that is always the same, as in
		// blobServices/default/containers, isn't a part of the type.
		if i%2 == 0 && !strings.Contains(s, "{") {
			words = join(words, singular(split(s)))
		}
	}
	name := func(words []string) string { return strings.Join(join([]string{"azure"}, words), "_") }
	out := []string{name(join(service, words))}
	if where := scope(address[:i]); where != nil {
		out = append(out, name(join(join(service, where), words)))
	}
	return out
}

// scope is what an address of Azure is in, if that isn't a resource group.
func scope(address string) []string {
	segments := strings.Split(strings.Trim(address, "/"), "/")
	switch last := len(segments) - 1; {
	case address == "":
		return []string{"tenant"}
	case last == 0:
		return []string{"scope"}
	case strings.EqualFold(segments[last-1], "subscriptions"):
		return []string{"subscription"}
	case strings.EqualFold(segments[last-1], "resourceGroups"):
		return []string{"resource", "group"}
	case strings.EqualFold(segments[last-1], "managementGroups"):
		return []string{"management", "group"}
	case strings.Contains(segments[last-1], "{"):
		return []string{"resource"}
	}
	if names := official(address); names != nil {
		return strings.Split(strings.TrimPrefix(names[0], "azure_"), "_")
	}
	return nil
}

// KindNames is Names for Kubernetes, where every address says which group,
// version and kind it has, and the address itself has the words of a kind
// written together. A version that isn't stable is always in the name. So the
// first stable one finds the short name free.
func KindNames(provider, group, ver, kind string) []string {
	service, _, _ := strings.Cut(group, ".")
	if service == "" {
		service = "core"
	}
	name := func(parts ...[]string) string {
		out := []string{provider}
		for _, p := range parts {
			out = join(out, p)
		}
		return strings.Join(out, "_")
	}
	long := name([]string{service}, []string{ver}, split(kind))
	if !stable.MatchString(ver) {
		return []string{long}
	}
	return []string{name([]string{service}, split(kind)), long}
}
