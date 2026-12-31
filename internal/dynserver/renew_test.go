package dynserver

import (
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ubiquex/ubx-provider-dynamic/internal/auth"
	"github.com/ubiquex/ubx-provider-dynamic/internal/hosts"
	"github.com/ubiquex/ubx-provider-dynamic/internal/offline"
	"github.com/ubiquex/ubx-provider-dynamic/internal/restexec"
)

// entra stands in for the login of Azure and for its API, which takes only a token
// that is still good and works on a disk for a while.
type entra struct {
	mu     sync.Mutex
	life   time.Duration        // of a token
	work   time.Duration        // on a disk
	good   map[string]time.Time // until when each token is
	gives  int                  // the status of the next logins, 0 for a token
	tokens int
	begun  time.Time
	put    int
	there  bool // the disk
	late   int  // requests with a token that isn't good
}

func (e *entra) set(f func()) { e.mu.Lock(); defer e.mu.Unlock(); f() }

func newEntra(t *testing.T, x *api, e *entra) {
	t.Helper()
	offline.Need(t)
	for name, v := range map[string]string{"AZURE_TENANT_ID": "11111111-1111-1111-1111-111111111111", "AZURE_CLIENT_ID": "made-up", "AZURE_CLIENT_SECRET": "made-up"} {
		t.Setenv(name, v)
	}
	e.good = map[string]time.Time{}
	says := func(w http.ResponseWriter, code int, text string) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		fmt.Fprint(w, text)
	}
	offline.Serve(t, "login.microsoftonline.com", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.mu.Lock()
		defer e.mu.Unlock()
		if at, ok := strings.CutSuffix(r.URL.Path, "/v2.0/.well-known/openid-configuration"); ok {
			says(w, 200, fmt.Sprintf(`{"token_endpoint": "https://%s%s/token", "authorization_endpoint": "https://%[1]s%[2]s/authorize", "issuer": "https://%[1]s%[2]s"}`, r.Host, at))
			return
		}
		if e.gives != 0 {
			says(w, e.gives, `{"error": "invalid_client", "error_description": "AADSTS7000222: made-up-in-an-error"}`)
			return
		}
		e.tokens++
		token := fmt.Sprintf("token-%d", e.tokens)
		e.good[token] = time.Now().Add(e.life)
		says(w, 200, fmt.Sprintf(`{"access_token": %q, "token_type": "Bearer", "expires_in": %d}`, token, int(e.life.Seconds())))
	}))
	offline.Serve(t, "management.azure.com", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.mu.Lock()
		defer e.mu.Unlock()
		if !time.Now().Before(e.good[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]) {
			e.late++
			says(w, 401, `{"error": {"code": "ExpiredAuthenticationToken"}}`)
			return
		}
		done := time.Since(e.begun) > e.work
		switch r.Method + " " + r.URL.Path {
		case "PUT /disks/d":
			e.put++
			e.there = true
			e.begun = time.Now()
			w.Header().Set("Azure-AsyncOperation", "https://management.azure.com/ops/1")
			w.Header().Set(soonAgain, "50")
			says(w, 201, is("Creating"))
		case "GET /ops/1":
			w.Header().Set(soonAgain, "50")
			says(w, 200, map[bool]string{true: `{"status": "Succeeded"}`, false: `{"status": "InProgress"}`}[done])
		case "GET /disks/d":
			if !e.there {
				says(w, 404, `{}`)
				return
			}
			says(w, 200, is(map[bool]string{true: "Succeeded", false: "Creating"}[done]))
		default:
			t.Errorf("the API was asked %s %s", r.Method, r.URL)
		}
	}))
	a, err := auth.Build("azure", nil)
	if err != nil {
		t.Fatal(err)
	}
	may, err := hosts.Allow([]string{"login.microsoftonline.com", "management.azure.com"})
	if err != nil {
		t.Fatal(err)
	}
	x.rt.Client = restexec.NewClient("https://management.azure.com", a)
	x.rt.Client.Hosts = may
	x.s.WaitLimit = 15 * time.Second
}

// A token is good for a second here, and the work on a disk goes on for longer. No
// request goes out with an old one.
func TestTheLoginIsRenewedInALongWait(t *testing.T) {
	x := newDisks(t)
	e := &entra{life: time.Second, work: 2500 * time.Millisecond}
	newEntra(t, x, e)
	x.must(nil, planned)
	if e.tokens < 3 || e.late > 0 || e.put != 1 {
		t.Errorf("%d tokens, %d requests with an old one, %d creates", e.tokens, e.late, e.put)
	}
}

// The API can stop taking a token before its time.
func TestALoginThatEndsBeforeItsTime(t *testing.T) {
	for name, when := range map[string]func(e *entra) bool{
		"before the create": func(e *entra) bool { return e.tokens > 0 },
		"in the wait":       func(e *entra) bool { return e.put > 0 },
	} {
		t.Run(name, func(t *testing.T) {
			x := newDisks(t)
			e := &entra{life: time.Hour, work: 400 * time.Millisecond}
			newEntra(t, x, e)
			if name == "before the create" {
				if err := x.rt.Client.Ready(t.Context()); err != nil { // the provider has done something with it
					t.Fatal(err)
				}
			}
			over := make(chan struct{})
			go func() {
				defer close(over)
				for ended := false; !ended; time.Sleep(time.Millisecond) {
					e.set(func() {
						if ended = when(e); ended {
							clear(e.good)
						}
					})
				}
			}()
			if name == "before the create" {
				<-over
			}
			x.must(nil, planned)
			<-over
			if e.tokens != 2 || e.late != 1 || e.put != 1 {
				t.Errorf("%d tokens, %d requests with an old one, %d creates", e.tokens, e.late, e.put)
			}
		})
	}
}

// Who gives the login is away for a while, and then there is one again. Or there is
// none any more, and then nobody can look: the end isn't known, and the error says
// what to do.
func TestNoLoginInAWait(t *testing.T) {
	x := newDisks(t)
	e := &entra{life: time.Second, work: 3 * time.Second}
	newEntra(t, x, e)
	after := func(d time.Duration, gives int) {
		time.AfterFunc(d, func() { e.set(func() { e.gives = gives }) })
	}
	after(100*time.Millisecond, 503)
	after(2*time.Second, 0)
	x.must(nil, planned)
	if e.put != 1 || e.late > 0 {
		t.Errorf("%d creates, %d requests with an old token", e.put, e.late)
	}

	after(100*time.Millisecond, 401)
	e.set(func() { e.there = false })
	begun := time.Now()
	_, err := x.s.ApplyResourceChange(t.Context(), x.creates(planned))
	if err == nil || !strings.Contains(err.Error(), "how it ended isn't known: no login for Azure") || !strings.Contains(err.Error(), "AADSTS7000222. Run `az login`") || strings.Contains(err.Error(), "made-up-in") {
		t.Errorf("it says %v", err)
	}
	if e.put != 2 || time.Since(begun) > 5*time.Second {
		t.Errorf("%d creates, after %s", e.put, time.Since(begun))
	}
}
