package settings

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"github.com/ubiquex/ubx-provider-dynamic/internal/hosts"
)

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

// Hosts are all that an address of a provider can be at, whatever a stack says, for
// the talks_to of a manifest. One that has a region in it is *.example.com. The
// ones that only a setting names aren't there, and neither are those that can't
// exist (RFC 2606).
func Hosts(provider, address string) ([]string, error) {
	all := []string{address}
	for name, part := range providers[provider].parts {
		var with []string
		for _, one := range all {
			if !strings.Contains(one, "{"+name+"}") {
				with = append(with, one)
				continue
			}
			for _, is := range part.can {
				with = append(with, strings.ReplaceAll(one, "{"+name+"}", is))
			}
		}
		all = with
	}
	var out []string
	for _, one := range all {
		u, err := url.Parse(one)
		if err != nil || u.Host == "" || strings.ContainsAny(one, "{}") {
			return nil, fmt.Errorf("%q isn't an address of %s", address, provider)
		}
		host := u.Hostname()
		if i := strings.LastIndex(host, "*"); i >= 0 {
			host = host[i:]
		}
		for _, all := range providers[provider].wide {
			if strings.HasSuffix(host, all[1:]) {
				host = all
			}
		}
		if hosts.Local(host) {
			host = "localhost"
		}
		if !strings.HasSuffix(host, ".invalid") {
			out = append(out, host)
		}
	}
	return out, nil
}
