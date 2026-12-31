package auth

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/ubiquex/ubx-provider-dynamic/internal/hosts"
	"github.com/ubiquex/ubx-provider-dynamic/internal/settings"
)

// The APIs whose login is a token or a key that a person has made.

var cloudflare = &own{
	is: "Cloudflare", do: "Set CLOUDFLARE_API_TOKEN. The Cloudflare dashboard makes one under My Profile, API Tokens",
	needs: Needs{Environment: []string{"CLOUDFLARE_API_TOKEN"}},
	goes:  at("api.cloudflare.com"), to: "api.cloudflare.com",
	find: fromVariable("CLOUDFLARE_API_TOKEN"),
}

// digitalocean has the names of the Terraform provider and of doctl.
var digitalocean = &own{
	is: "DigitalOcean", do: "Set DIGITALOCEAN_TOKEN. The control panel of DigitalOcean makes one under API",
	needs: Needs{Environment: []string{"DIGITALOCEAN_TOKEN", "DIGITALOCEAN_ACCESS_TOKEN"}},
	goes:  at("api.digitalocean.com"), to: "api.digitalocean.com",
	find: fromVariable("DIGITALOCEAN_TOKEN", "DIGITALOCEAN_ACCESS_TOKEN"), account: digitalOceanTeam,
}

func fromVariable(names ...string) func(context.Context, *login) (*pass, error) {
	return func(context.Context, *login) (*pass, error) {
		_, token := firstOf(names...)
		if token == "" {
			return nil, unset(names...)
		}
		return bearer(token, time.Time{}), nil
	}
}

var datadog = &own{
	is: "Datadog", do: "Set DD_API_KEY and DD_APP_KEY. Datadog makes both under Organization Settings",
	needs: Needs{Environment: []string{"DD_API_KEY", "DATADOG_API_KEY", "DD_APP_KEY", "DATADOG_APP_KEY"}},
	// The setting is one of the sites of Datadog, and a snapshot can't have another.
	goes: func(_ settings.Values, u *url.URL) bool { return at(settings.DatadogAPIs()...)(settings.Values{}, u) },
	to:   "a site of Datadog",
	find: func(context.Context, *login) (*pass, error) {
		out := &pass{header: http.Header{}}
		for header, names := range map[string][]string{"DD-API-KEY": {"DD_API_KEY", "DATADOG_API_KEY"}, "DD-APPLICATION-KEY": {"DD_APP_KEY", "DATADOG_APP_KEY"}} {
			_, key := firstOf(names...)
			if key == "" {
				return nil, unset(names...)
			}
			out.header.Set(header, key)
		}
		return out, nil
	},
}

// github takes the login of gh, in the order of `gh help environment`. A token for
// github.com isn't sent to a GitHub that somebody runs themselves: the setting that
// names it is in a program, and a plan already reads there.
var github = &own{
	is: "GitHub", do: "Run `gh auth login`, or set GH_TOKEN. For a GitHub Enterprise Server run `gh auth login --hostname <server>`, or set GH_ENTERPRISE_TOKEN",
	needs: Needs{Environment: []string{"GH_TOKEN", "GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN", "GH_CONFIG_DIR"}},
	goes: func(v settings.Values, u *url.URL) bool {
		return at("api.github.com")(v, u) || atServer(v, u)
	},
	to: "api.github.com, and to the server of the settings",
	find: func(ctx context.Context, l *login) (*pass, error) {
		address, err := l.v.Fill("{server}")
		if err != nil {
			address = "https://api.github.com"
		}
		u, err := url.Parse(address)
		if err != nil {
			return nil, err
		}
		names, host := githubTokens(u.Hostname())
		if _, token := firstOf(names...); token != "" {
			return bearer(token, time.Time{}), nil
		}
		token, err := run(ctx, "`gh auth token --hostname "+host+"`", nil, "gh", "auth", "token", "--hostname", host)
		if err != nil {
			return nil, says(err).with("%s aren't set, and %s", strings.Join(names, " and "))
		}
		return bearer(strings.TrimSpace(string(token)), time.Time{}), nil
	},
}

// githubTokens are the variables with a token for the API at a host, and what gh
// calls that GitHub.
func githubTokens(host string) (names []string, server string) {
	host = strings.ToLower(host)
	if own, ok := strings.CutPrefix(host, "api."); ok && (own == "github.com" || strings.HasSuffix(own, ".ghe.com")) {
		return []string{"GH_TOKEN", "GITHUB_TOKEN"}, own
	}
	return []string{"GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN"}, host
}

// atServer is that an address is at the server that a stack names.
func atServer(v settings.Values, u *url.URL) bool {
	server, err := v.Fill("{server}")
	if err != nil {
		return false
	}
	named, err := url.Parse(server)
	return err == nil && named.Host != "" && hosts.Same(named, u)
}
