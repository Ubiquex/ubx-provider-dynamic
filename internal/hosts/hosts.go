// Package hosts says where a provider may send a request. Every request that
// leaves the program is checked here first: those with a login in them, and those
// that get one.
package hosts

import (
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

// ErrNotDeclared is for a host that the snapshot of a provider doesn't declare.
var ErrNotDeclared = errors.New("a host that this provider doesn't declare")

// Refused is the error of Check. Nothing was sent to that address.
type Refused struct{ why error }

func (r *Refused) Error() string { return r.why.Error() + ". Nothing was sent there" }
func (r *Refused) Unwrap() error { return r.why }

// Allowed are the hosts that a provider may send to: those in the talks_to of
// its manifest, and those that a setting names. nil is for a program that has no
// manifest, because it was given its address and its login itself. It may send to
// each host, but only with https.
type Allowed struct {
	declared []string
	named    []*url.URL
}

// A host, or everything that ends with one. It has two parts at least, so there is no
// *.com.
var form = regexp.MustCompile(`^(\*\.)?[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)*\.[a-z][a-z0-9-]*[a-z0-9]$`)

// Allow is the list of what a manifest declares.
func Allow(declared []string) (*Allowed, error) {
	for _, d := range declared {
		if d != "localhost" && !form.MatchString(d) {
			return nil, fmt.Errorf("the manifest of this provider has %q in talks_to, and that isn't a host", d)
		}
	}
	return &Allowed{declared: declared}, nil
}

// With is the list and the addresses that settings name. Of each the scheme, the
// host and the port count.
func (a *Allowed) With(named ...string) (*Allowed, error) {
	if a == nil || len(named) == 0 {
		return a, nil
	}
	out := &Allowed{declared: a.declared, named: slices.Clone(a.named)}
	for _, n := range named {
		u, err := url.Parse(n)
		if err != nil || u.Host == "" {
			return nil, fmt.Errorf("%q isn't an address", n)
		}
		out.named = append(out.named, u)
	}
	return out, nil
}

// Check refuses an address that isn't on the list, and one without https. Only this machine
// can have http, and it has to be on the list too.
func (a *Allowed) Check(u *url.URL) error {
	host := strings.ToLower(u.Hostname())
	local := Local(host)
	if u.Scheme != "https" && !(u.Scheme == "http" && local) {
		return &Refused{fmt.Errorf("%s://%s: a request leaves only with https", u.Scheme, u.Host)}
	}
	if u.User != nil {
		return &Refused{fmt.Errorf("the address of %s has a login in it", u.Host)}
	}
	if a == nil {
		return nil
	}
	for _, n := range a.named {
		if Same(n, u) {
			return nil
		}
	}
	if slices.ContainsFunc(a.declared, func(d string) bool {
		if d == "localhost" {
			return local
		}
		end, wide := strings.CutPrefix(d, "*")
		return Port(u) == "443" && (host == d || wide && strings.HasSuffix(host, end))
	}) {
		return nil
	}
	return &Refused{fmt.Errorf("%s is %w, and it declares %s", u.Host, ErrNotDeclared, a)}
}

// String is the list for a person.
func (a *Allowed) String() string {
	all := slices.Clone(a.declared)
	for _, n := range a.named {
		if !slices.Contains(all, n.Host) {
			all = append(all, n.Host)
		}
	}
	if len(all) == 0 {
		return "no host, because its manifest has no talks_to and no setting names one. A snapshot from before that has to be made again"
	}
	return strings.Join(all, ", ")
}

// Guard makes a transport refuse what Check refuses, for the clients of others that
// get a login. own is that a host is an address inside this machine, which nobody
// declares. That isn't asked through a proxy either: there it is another machine.
func (a *Allowed) Guard(t *http.Transport, own func(host string) bool) {
	// A transport asks for a proxy before it connects, and an error ends the
	// request. It goes on without asking only where it is connected already.
	proxy := t.Proxy
	t.Proxy = func(req *http.Request) (*url.URL, error) {
		if own(req.URL.Hostname()) {
			return nil, nil
		}
		if err := a.Check(req.URL); err != nil {
			return nil, err
		}
		if proxy == nil {
			return nil, nil
		}
		return proxy(req)
	}
}

// Same is that two addresses have the same scheme, host and port, and the second
// one no login in it.
func Same(a, b *url.URL) bool {
	return b.User == nil && strings.EqualFold(a.Scheme, b.Scheme) && strings.EqualFold(a.Hostname(), b.Hostname()) && Port(a) == Port(b)
}

// Port is the port of an address, also if it doesn't say one.
func Port(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	return map[string]string{"https": "443", "http": "80"}[strings.ToLower(u.Scheme)]
}

// Local is that a host is this machine.
func Local(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.IsLoopback()
}
