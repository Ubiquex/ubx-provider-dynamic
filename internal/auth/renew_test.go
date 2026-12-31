package auth

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ubiquex/ubx-provider-dynamic/internal/restexec"
)

func TestRenews(t *testing.T) {
	got := time.Now()
	for life, before := range map[time.Duration]time.Duration{time.Hour: 4 * time.Minute, 24 * time.Hour: 4 * time.Minute, time.Minute: 15 * time.Second, 0: 0} {
		if at := renews(got, got.Add(life)); at != got.Add(life-before) {
			t.Errorf("a login for %s is renewed %s before its end", life, got.Add(life).Sub(at))
		}
	}
}

// Shortly before the end, who gives a login can be away. The old one is still good.
func TestAnOldLoginIsUsedToItsEnd(t *testing.T) {
	w := newWorld(t)
	status := 200
	w.answers(imds, func(*http.Request, string) (int, string) {
		return status, `{"access_token": "of-the-machine", "expires_in": 2}`
	})
	built, err := Build("google", nil)
	if err != nil {
		t.Fatal(err)
	}
	v := valuesOf(t, "google", nil)
	a := built.(restexec.Placed).For(v, mayOf(t, "google", v))
	ask := func() error {
		req, _ := http.NewRequest("GET", pubsub, nil)
		return a.Apply(req)
	}
	begun := time.Now()
	if err := ask(); err != nil {
		t.Fatal(err)
	}
	status = 503
	for time.Since(begun) < 1800*time.Millisecond {
		if err := ask(); err != nil {
			t.Fatalf("after %s: %v", time.Since(begun), err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(w.got) < 2 {
		t.Error("nobody asked for a new one")
	}
	time.Sleep(time.Until(begun.Add(2100 * time.Millisecond)))
	err = ask()
	later, _ := err.(interface{ Later() bool })
	if err == nil || !later.Later() || !strings.Contains(err.Error(), "HTTP 503") {
		t.Errorf("it says %v", err)
	}
}

// A token that a person has made has no end that is known. If the API doesn't take
// it, there is no other one.
func TestATokenOfAVariableIsNotRenewed(t *testing.T) {
	w := newWorld(t)
	w.Setenv("CLOUDFLARE_API_TOKEN", "made-up")
	built, err := Build("cloudflare", nil)
	if err != nil {
		t.Fatal(err)
	}
	v := valuesOf(t, "cloudflare", nil)
	a := built.(restexec.Placed).For(v, mayOf(t, "cloudflare", v))
	req, _ := http.NewRequest("GET", "https://api.cloudflare.com/client/v4/user", nil)
	if err := a.Apply(req); err != nil {
		t.Fatal(err)
	}
	r := a.(restexec.Renewer)
	if r.Renew(req, &restexec.APIError{StatusCode: 401}) {
		t.Error("it takes the same token for a new one")
	}
	w.Setenv("CLOUDFLARE_API_TOKEN", "another")
	if r.Renew(req, &restexec.APIError{StatusCode: 403}) {
		t.Error("a 403 is about what the login may do")
	}
	if !r.Renew(req, &restexec.APIError{StatusCode: 401}) {
		t.Error("there is another one now")
	}
	if !r.Renew(req, &restexec.APIError{StatusCode: 401}) { // another request had the old one too
		t.Error("the new one is there already")
	}
}
