package about

import (
	"strings"

	"github.com/ubiquex/ubx-provider-dynamic/internal/typename"
)

// places are the parts of an address that say where a thing is, and not what it
// is or what it belongs to.
var places = map[string]bool{"subscriptions": true, "resourcegroups": true, "providers": true, "projects": true, "locations": true,
	"regions": true, "zones": true, "global": true, "accounts": true, "user": true, "users": true, "folders": true}

// Place is what a thing is called and what it is in, from its address: channel,
// partner namespace, and Event Grid for
// /subscriptions/{}/resourceGroups/{}/providers/Microsoft.EventGrid/partnerNamespaces/{}/channels/{}.
func Place(address string) (in []string, service string) {
	segments := strings.Split(strings.Trim(address, "/"), "/")
	if strings.HasPrefix(address, "//") {
		service, segments = typename.GoogleService(address), segments[1:]
	}
	for i := len(segments) - 2; i >= 0; i-- {
		if strings.EqualFold(segments[i], "providers") && strings.Contains(segments[i+1], ".") {
			service, segments = segments[i+1], segments[i+2:]
			break
		}
	}
	for i, s := range segments {
		last := i == len(segments)-1
		if strings.HasPrefix(s, "{") || !last && !strings.HasPrefix(segments[i+1], "{") || i < len(segments)-2 && (places[strings.ToLower(s)] || service == "" && s == "namespaces") {
			continue
		}
		if name := spoken(typename.Words(s)); name != "" && (len(in) == 0 || in[0] != name) {
			in = append([]string{name}, in...)
		}
	}
	return in, Service(service)
}

// Service is what people call a service that a spec calls name.
func Service(name string) string {
	if known := services[name]; known != "" {
		return known
	}
	if _, kind, ok := strings.Cut(name, "."); ok && strings.ToLower(name[:len(name)-len(kind)-1]) != "microsoft" {
		name = strings.Replace(name, ".", " ", 1) // another company's, such as Dynatrace
	} else if ok {
		name = kind
	}
	return strings.Join(strings.Fields(strings.Join(parts(strings.ReplaceAll(name, "_", " ")), " ")), " ")
}

// Kind is what a type of AWS is called: user pool group for UserPoolGroup.
func Kind(name string) string {
	var out []string
	for _, p := range parts(name) {
		if p != strings.ToUpper(p) {
			p = strings.ToLower(p)
		}
		out = append(out, p)
	}
	return strings.Join(out, " ")
}

func spoken(words []string) string {
	out := make([]string, len(words))
	for i, w := range words {
		out[i] = w
		if long := whole[w]; long != "" {
			out[i] = long
		}
		if spelled[w] {
			out[i] = strings.ToUpper(w)
		}
	}
	return strings.ReplaceAll(strings.Join(out, " "), "request request", "request")
}

// whole are the words that an address has in short.
var whole = map[string]string{"b": "bucket", "o": "object", "org": "organization", "pull": "pull request", "repo": "repository", "hook": "webhook"}

// spelled are words that are said letter by letter.
var spelled = func() map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.Fields("ai api acl bgp cdn cidr csr db dlp dns gcp gpu gre hsm http https iam idp ip ipsec jwt kms lan llm mcp nat nfs oidc rum saml scim sdk smb sql ssh ssl ssm sso tcp tls udp url vm vpc vpn waf wan") {
		out[w] = true
	}
	return out
}()
