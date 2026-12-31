package restexec

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// away is a login that isn't there the first times, for a moment or for good.
type away struct {
	later bool
	times int
	asked int
}

type noLogin struct{ later bool }

func (e noLogin) Error() string { return "no login for it. Run it" }
func (e noLogin) Later() bool   { return e.later }

func (a *away) Apply(*http.Request) error {
	if a.asked++; a.asked <= a.times {
		return noLogin{a.later}
	}
	return nil
}

func TestNoLogin(t *testing.T) {
	got, answer := 0, http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if got++; answer == 0 {
			panic(http.ErrAbortHandler) // the connection is lost
		}
		w.WriteHeader(answer)
	}))
	defer srv.Close()
	to := func(a *away) *Client {
		c := NewClient(srv.URL, a)
		c.Retry = RetryPolicy{MaxAttempts: 4, InitialBackoff: time.Millisecond, MaxBackoff: time.Millisecond}
		return c
	}

	gone := &away{times: 99}
	err := to(gone).Ready(context.Background())
	if !errors.As(err, new(*NoLogin)) || err.Error() != "no login for it. Run it" {
		t.Errorf("it says %v", err)
	}
	if _, _, _, err = to(gone).Do(context.Background(), "GET", "/", nil); !IsTerminal(err) || gone.asked != 2 || got != 0 {
		t.Errorf("%v, asked %d times, %d requests", err, gone.asked, got)
	}
	moment := &away{later: true, times: 2}
	if _, _, _, err := to(moment).Do(context.Background(), "GET", "/", nil); err != nil || moment.asked != 3 || got != 1 {
		t.Errorf("%v, asked %d times, %d requests", err, moment.asked, got)
	}
	if _, _, _, err := to(&away{later: true, times: 99}).Do(context.Background(), "GET", "/", nil); IsTerminal(err) {
		t.Errorf("it can come back, and that counts as the end: %v", err)
	}
	// A request that had no answer can have done its work, and then no login says
	// nothing about it.
	answer = 0
	second := &fails{after: 1}
	c := to(nil)
	c.Authenticator = second
	if _, _, _, err := c.Do(context.Background(), "PUT", "/", nil); !errors.As(err, new(*NoLogin)) || IsTerminal(err) {
		t.Errorf("it counts as nothing done: %v", err)
	}
}

// fails has a login for the first requests only.
type fails struct{ after, asked int }

func (f *fails) Apply(*http.Request) error {
	if f.asked++; f.asked > f.after {
		return noLogin{}
	}
	return nil
}
