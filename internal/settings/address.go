package settings

import "regexp"

// The addresses of the specs in which something is a setting. A spec has the one
// of a region or a site, and Kubernetes has none, so that a list needs one that
// doesn't exist.
var addresses = map[string][]struct {
	is *regexp.Regexp
	to string
}{
	"aws":        {{regexp.MustCompile(`^https://([a-z0-9-]+)\.[a-z]+(-[a-z]+)+-\d\.amazonaws\.com$`), "https://$1.{region}.{domain}"}},
	"github":     {{regexp.MustCompile(`^https://api\.github\.com$`), "{server}"}},
	"kubernetes": {{regexp.MustCompile(`^https://kubernetes\.example\.invalid$`), "{server}"}},
	"datadog":    {{regexp.MustCompile(`^https://api\.datadoghq\.com$`), "https://api.{site}"}},
}

// Address is an address of a provider with its settings in it, as {names}. One
// that doesn't depend on them stays, and so does one that has them already.
func Address(provider, address string) string {
	for _, a := range addresses[provider] {
		if a.is.MatchString(address) {
			return a.is.ReplaceAllString(address, a.to)
		}
	}
	return address
}
