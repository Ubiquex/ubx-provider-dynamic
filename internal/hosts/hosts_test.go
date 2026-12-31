package hosts

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func list(t *testing.T, declared []string, named ...string) *Allowed {
	t.Helper()
	a, err := Allow(declared)
	if err != nil {
		t.Fatal(err)
	}
	if a, err = a.With(named...); err != nil {
		t.Fatal(err)
	}
	return a
}

func TestCheck(t *testing.T) {
	declared := []string{"api.example.com", "*.amazonaws.com"}
	named := []string{"https://github.example.org:8443/api/v3", "http://localhost:6443"}
	for address, want := range map[string]string{
		"https://api.example.com/v1":                              "",
		"https://API.example.com":                                 "",
		"https://api.example.com:443/v1":                          "",
		"https://cloudcontrolapi.eu-central-1.amazonaws.com":      "",
		"https://github.example.org:8443/api/v3/repos":            "",
		"http://localhost:6443/api":                               "",
		"http://api.example.com/v1":                               "only with https",
		"ftp://api.example.com/v1":                                "only with https",
		"https://api.example.com:8443/v1":                         "doesn't declare",
		"https://example.com":                                     "doesn't declare",
		"https://api.example.com.evil.net":                        "doesn't declare",
		"https://api.example.com./":                               "doesn't declare",
		"https://evilamazonaws.com":                               "doesn't declare",
		"https://amazonaws.com":                                   "doesn't declare",
		"https://amazonaws.com.evil.net":                          "doesn't declare",
		"https://github.example.org/api/v3":                       "doesn't declare",
		"http://github.example.org:8443/api/v3":                   "only with https",
		"http://127.0.0.1:8080":                                   "doesn't declare",
		"https://localhost":                                       "doesn't declare",
		"https://169.254.169.254/latest":                          "doesn't declare",
		"https://user:made-up-password@api.example.com":           "has a login in it",
		"https://api.example.com@evil.net/":                       "has a login in it",
		"https://made-up-token@cloudcontrolapi.x.amazonaws.com/x": "has a login in it",
	} {
		u, err := url.Parse(address)
		if err != nil {
			t.Fatal(err)
		}
		err = list(t, declared, named...).Check(u)
		if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "Nothing was sent")) {
			t.Errorf("%s: got %v, want %q", address, err, want)
		}
		if err != nil && strings.Contains(err.Error(), "made-up-") {
			t.Errorf("%s: the text has the login in it: %v", address, err)
		}
		if (want == "doesn't declare") != errors.Is(err, ErrNotDeclared) {
			t.Errorf("%s: %v", address, err)
		}
	}
}

// localhost is every name of this machine, with every port, and only where a
// manifest says so.
func TestCheckLocalhost(t *testing.T) {
	for _, address := range []string{"http://localhost:1", "http://127.0.0.1:8080", "http://[::1]:8080", "https://localhost"} {
		u, _ := url.Parse(address)
		if err := list(t, []string{"localhost"}).Check(u); err != nil {
			t.Error(err)
		}
		if err := list(t, []string{"example.com"}).Check(u); err == nil {
			t.Errorf("%s can be sent to", address)
		}
	}
	u, _ := url.Parse("http://example.com")
	if err := list(t, []string{"localhost", "example.com"}).Check(u); err == nil {
		t.Error("another host has no https and can be sent to")
	}
}

func TestNothingDeclaredIsNowhere(t *testing.T) {
	u, _ := url.Parse("https://example.com")
	if err := list(t, nil).Check(u); err == nil || !strings.Contains(err.Error(), "has to be made again") {
		t.Errorf("got %v", err)
	}
}

func TestAllowTakesHosts(t *testing.T) {
	for _, bad := range []string{"", "*", "*.com", "com", "https://example.com", "example.com:443", "example.com/x", "exa mple.com", "*example.com", "a.*.com", "10.0.0.1", "Example.com", "<b>.com", "example.com\n"} {
		if _, err := Allow([]string{bad}); err == nil {
			t.Errorf("%q is a host", bad)
		}
	}
	for _, good := range []string{"example.com", "*.example.com", "api.us5.datadoghq.com", "a-b.example.com", "localhost"} {
		if _, err := Allow([]string{good}); err != nil {
			t.Error(err)
		}
	}
}

// The library of somebody else makes requests with a login in them too.
func TestGuard(t *testing.T) {
	asked := map[string]int{}
	at := func(name, to string) *httptest.Server {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			asked[name]++
			if to != "" {
				http.Redirect(w, r, to, http.StatusTemporaryRedirect)
			}
		}))
		t.Cleanup(s.Close)
		return s
	}
	other := at("other", "")
	api := at("api", other.URL)
	tr := &http.Transport{}
	list(t, nil, api.URL).Guard(tr, func(host string) bool { return host == "own.example.com" })
	client := &http.Client{Transport: tr}
	for range 2 { // the second one has a connection already
		if _, err := client.Get(api.URL); !errors.Is(err, ErrNotDeclared) {
			t.Errorf("a redirect: %v", err)
		}
	}
	if _, err := client.Get(other.URL); !errors.Is(err, ErrNotDeclared) {
		t.Errorf("another host: %v", err)
	}
	if asked["api"] != 2 || asked["other"] != 0 {
		t.Errorf("asked %v", asked)
	}
	if _, err := tr.Proxy(httptest.NewRequest("GET", "http://own.example.com/", nil)); err != nil {
		t.Errorf("one of its own: %v", err)
	}
}
