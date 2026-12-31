package auth

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ubiquex/ubx-provider-dynamic/internal/hosts"
	"github.com/ubiquex/ubx-provider-dynamic/internal/restexec"
	"github.com/ubiquex/ubx-provider-dynamic/internal/secret"
	"github.com/ubiquex/ubx-provider-dynamic/internal/settings"
)

// The kinds of login in this file and beside it are the ones of ubx's own
// providers. Each one is named like its provider and takes the login from where
// people have it already, in the order that the tools of that API have. Unlike the
// kinds with params, a snapshot can't say where such a login goes: that is in the
// kind itself. So a snapshot of somebody else that asks for the login of a cloud
// can only use it with that cloud.

// own is one of these kinds.
type own struct {
	// is what a person calls the API, and do what they do to have a login for it.
	is, do string
	needs  Needs
	// goes is that a request with the login can go to an address, and to says the
	// same to a person.
	goes func(settings.Values, *url.URL) bool
	to   string
	// find is the login, from the first place that has one.
	find func(context.Context, *login) (*pass, error)
	// account compares the login with the settings, if it isn't nil. See account.go.
	account func(context.Context, *login, *pass) error
}

// pass is a login that was found, as a request has it.
type pass struct {
	header http.Header
	// until is when it runs out, if it does and that is known.
	until time.Time
	// through is how a cluster is reached, whose certificate only the login knows.
	through http.RoundTripper
	// by is what through was made from. With the same it is used again, with its
	// connections.
	by string
}

// bearer is a pass for the header that most APIs have.
func bearer(token string, until time.Time) *pass {
	return &pass{header: http.Header{"Authorization": {"Bearer " + token}}, until: until}
}

// kept is a login after it was found. It is the same for every For.
type kept struct {
	mu   sync.Mutex
	pass *pass
	got  time.Time // when it was found
}

// renews is from when on a login that was found then and runs out at until is
// looked for again: a few minutes before, so that there is time if who gives it is
// away for a moment. Azure, Google Cloud and AWS give a new one from five minutes
// before the end. A login that is short has a quarter of its time.
func renews(got, until time.Time) time.Time {
	return until.Add(-min(4*time.Minute, until.Sub(got)/4))
}

// login is one of the kinds for a stack.
type login struct {
	*own
	kept *kept
	v    settings.Values
	may  *hosts.Allowed
}

// owns are the kinds, by the name of the provider. The one of AWS is in sigv4.go,
// because it signs each request.
var owns = map[string]*own{
	"azure": azure, "google": google, "kubernetes": kubernetes,
	"github": github, "cloudflare": cloudflare, "datadog": datadog, "digitalocean": digitalocean,
}

func init() {
	for name, o := range owns {
		Register(name, func(map[string]any) (restexec.Authenticator, error) {
			return &login{own: o, kept: new(kept)}, nil
		}, func(map[string]any) (Needs, error) {
			return Needs{slices.Clone(o.needs.Environment), slices.Clone(o.needs.Hosts)}, nil
		})
	}
}

// Own is the login of a member of a provider, which has this type and these params.
// ubx's own providers have the kind that is named like them, whatever their specs or
// an older snapshot say.
func Own(provider, typeName string, params map[string]any) (string, map[string]any) {
	if provider == "aws" {
		// A signature is for one service, and only a member with a login has one. The
		// others have an address that doesn't exist (UBI-391).
		if service, ok := params["service"].(string); ok {
			return "aws", map[string]any{"service": service}
		}
		return typeName, params
	}
	if owns[provider] != nil {
		return provider, nil
	}
	return typeName, params
}

func (l *login) For(v settings.Values, may *hosts.Allowed) restexec.Authenticator {
	out := *l
	out.v, out.may = v, may
	return &out
}

// Apply puts the login on a request. It is looked for when the first request needs
// it: a provider starts, gives its schema and answers a plan without one.
func (l *login) Apply(req *http.Request) error {
	if !l.goes(l.v, req.URL) {
		return problemf("the login of %s is only sent to %s, and this request is for %s", l.is, l.to, req.URL.Host)
	}
	p, err := l.get(req.Context())
	if err != nil {
		return err
	}
	maps.Copy(req.Header, p.header.Clone())
	return nil
}

func (l *login) get(ctx context.Context) (*pass, error) {
	k := l.kept
	k.mu.Lock() // one looks for it, and the others wait
	defer k.mu.Unlock()
	if k.pass != nil && (k.pass.until.IsZero() || time.Now().Before(renews(k.got, k.pass.until))) {
		return k.pass, nil
	}
	p, err := l.fresh(ctx)
	if err != nil && k.pass != nil && time.Now().Before(k.pass.until) {
		return k.pass, nil // it is still good, and there are some minutes left to ask again
	}
	if err != nil {
		return nil, l.says(err)
	}
	k.put(p)
	return p, nil
}

// fresh is a login that was looked for now, for the account of the settings.
func (l *login) fresh(ctx context.Context) (*pass, error) {
	knowVariables(l.needs.Environment)
	p, err := l.find(ctx, l)
	if err == nil {
		for _, name := range []string{"Authorization", "DD-API-KEY", "DD-APPLICATION-KEY"} {
			token := strings.TrimPrefix(p.header.Get(name), "Bearer ")
			secret.Know(token)
			if strings.ContainsFunc(token, func(r rune) bool { return r <= ' ' || r > '~' }) {
				err = problemf("what was found has a space, a line break or another sign in it that no token has")
			}
		}
	}
	if err == nil && l.account != nil {
		err = l.account(ctx, l, p)
	}
	if err != nil {
		return nil, err
	}
	return p, nil
}

func (k *kept) put(p *pass) {
	if k.pass != nil && k.pass.by == p.by {
		p.through = k.pass.through
	}
	k.pass, k.got = p, time.Now()
}

// Renew is for a login that the API doesn't take any more, before its time: somebody
// has ended it, or the clocks differ. It reports whether there is another one now.
func (l *login) Renew(req *http.Request, no *restexec.APIError) bool {
	if no.StatusCode != http.StatusUnauthorized {
		return false
	}
	other := func(p *pass) bool {
		for name := range p.header {
			if !slices.Equal(p.header[name], req.Header[name]) {
				return true
			}
		}
		return false
	}
	k := l.kept
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.pass != nil && other(k.pass) {
		return true // another request has renewed it already
	}
	p, err := l.fresh(req.Context())
	if err != nil || !other(p) {
		return false
	}
	k.put(p)
	return true
}

// Transport is how a request goes out, if the login knows better than the rest of
// the program.
func (l *login) Transport() http.RoundTripper {
	l.kept.mu.Lock()
	defer l.kept.mu.Unlock()
	if l.kept.pass == nil {
		return nil
	}
	return l.kept.pass.through
}

// says is why there is no login, with what a person can do.
func (l *login) says(err error) error {
	p := says(err)
	if p.whole {
		return p
	}
	return &problem{text: fmt.Sprintf("no login for %s: %s. %s", l.is, p.text, l.do), later: p.later}
}

// problem is why there is no login. Its text is made in this package, and never has
// something from an answer or a file in it: that can have the login in it. later is
// that the same can work in a moment, and whole that the text needs nothing more.
type problem struct {
	text         string
	later, whole bool
}

func (p *problem) Error() string { return p.text }
func (p *problem) Later() bool   { return p.later }

func problemf(format string, args ...any) *problem {
	return &problem{text: fmt.Sprintf(format, args...)}
}

// with is a problem in a longer text, with %s where its own is.
func (p *problem) with(format string, before ...any) *problem {
	return &problem{text: fmt.Sprintf(format, append(before, p.text)...), later: p.later}
}

// secrets are the variables with a login, or with a part of one.
var secrets = []string{
	"AWS_ACCESS_KEY_ID", "AWS_ACCESS_KEY", "AWS_SECRET_ACCESS_KEY", "AWS_SECRET_KEY", "AWS_SESSION_TOKEN", "AWS_CONTAINER_AUTHORIZATION_TOKEN",
	"AZURE_CLIENT_SECRET", "AZURE_CLIENT_CERTIFICATE_PASSWORD", "IDENTITY_HEADER",
	"CLOUDFLARE_API_TOKEN", "DD_API_KEY", "DATADOG_API_KEY", "DD_APP_KEY", "DATADOG_APP_KEY", "DIGITALOCEAN_TOKEN", "DIGITALOCEAN_ACCESS_TOKEN",
	"GH_TOKEN", "GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN",
}

// knowVariables is that nothing says what is in these, as far as they are a secret. No
// others are read. A proxy can have a password.
func knowVariables(needs []string) {
	for _, name := range needs {
		if slices.Contains(secrets, name) {
			secret.Know(os.Getenv(name))
		}
	}
	for _, name := range []string{"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy"} {
		knowPassword(os.Getenv(name))
	}
}

// knowPassword is the one in an address.
func knowPassword(address string) {
	if u, err := url.Parse(address); err == nil && u.User != nil {
		password, _ := u.User.Password()
		secret.Know(password)
	}
}

// firstOf is the first of these variables that is set.
func firstOf(names ...string) (name, value string) {
	for _, name := range names {
		if v := os.Getenv(name); v != "" {
			return name, v
		}
	}
	return "", ""
}

// unset is that none of these variables is.
func unset(names ...string) *problem {
	is := "isn't"
	if len(names) > 1 {
		is = "aren't"
	}
	return problemf("%s %s set", strings.Join(names, " and "), is)
}

// at is that an address is one of these hosts, at the port of https.
func at(all ...string) func(settings.Values, *url.URL) bool {
	return func(_ settings.Values, u *url.URL) bool {
		return u.Scheme == "https" && hosts.Port(u) == "443" && slices.Contains(all, strings.ToLower(u.Hostname()))
	}
}

// belongs are the variables with a login that goes to its own API only, also if it
// is another kind that reads them: api_key_header and oauth2_client_credentials
// send a variable where their params say, and those are in the snapshot.
func belongs(name string, v settings.Values, u *url.URL) error {
	for _, provider := range slices.Sorted(maps.Keys(owns)) {
		o := owns[provider]
		if !slices.Contains(o.needs.Environment, name) {
			continue
		}
		goes := o.goes(v, u) || at(o.needs.Hosts...)(v, u)
		if o == github && goes {
			names, _ := githubTokens(u.Hostname())
			goes = slices.Contains(names, name)
		}
		if goes {
			return nil
		}
		return problemf("%s is a login of %s and is only sent to %s, and this request is for %s", name, o.is, o.to, u.Host)
	}
	if slices.Contains(awsEnvironment, name) {
		return problemf("%s is a login of AWS. It signs a request, and is never sent itself", name)
	}
	return nil
}

// says is what of an error can be shown.
func says(err error) *problem {
	var p *problem
	if errors.As(err, &p) {
		return p
	}
	if text, later := saysHTTP(err); text != "" {
		return &problem{text: text, later: later}
	}
	return &problem{text: "it can't be used, for a reason that isn't shown because the login could be in it"}
}
