package settings

import "regexp"

// Where the address of a thing has what a setting says. It is what the thing is
// in, so it has something behind it: at the end of a path it is the thing itself,
// as for a namespace of Kubernetes.
//
// It doesn't count further inside. The account in the body of something can be
// another one, and so can the project that a network is shared with.
var stands = map[string][]struct {
	at      *regexp.Regexp
	setting string
}{
	"azure":      {{regexp.MustCompile(`(?i)^/subscriptions/\{([^{}]+)\}/`), "subscription_id"}},
	"google":     {{regexp.MustCompile(`^/?(?:[^{}]*/)?projects/\{\+?([^{}]+)\}[/:]`), "project"}},
	"cloudflare": {{regexp.MustCompile(`^/accounts/\{([^{}]+)\}/`), "account_id"}},
	"github":     {{regexp.MustCompile(`^/(?:repos|orgs|scim/v2/organizations)/\{([^{}]+)\}/`), "owner"}},
	"kubernetes": {{regexp.MustCompile(`^/[^{}]*/namespaces/\{([^{}]+)\}/`), "namespace"}},
}

// StandsFor is the parameter in the path of a thing that a setting has the value
// for, and the name of the setting. Both are "" if there is none.
func StandsFor(provider, path string) (param, setting string) {
	for _, s := range stands[provider] {
		if m := s.at.FindStringSubmatch(path); m != nil {
			return m[1], s.setting
		}
	}
	return "", ""
}
