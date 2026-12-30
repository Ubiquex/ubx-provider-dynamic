package restexec

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// "It exists" after an attempt without an answer can be about what that attempt
// made, so it is no refusal.
func TestAnAnswerToASecondAttemptIsUnclear(t *testing.T) {
	for _, c := range []struct {
		first, second int
		terminal      bool
	}{
		{0, 409, false}, {503, 412, false}, {429, 409, true}, {0, 400, true}, {409, 0, true},
	} {
		n := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			code := []int{c.first, c.second}[min(n, 1)]
			if n++; code == 0 {
				conn, _, _ := w.(http.Hijacker).Hijack()
				conn.Close()
				return
			}
			w.WriteHeader(code)
		}))
		client := NewClient(srv.URL, nil)
		client.Retry = RetryPolicy{MaxAttempts: 2, InitialBackoff: time.Millisecond}
		_, _, _, err := client.Send(context.Background(), Call{Method: "PUT", Path: "/a", Body: map[string]any{}})
		if IsTerminal(err) != c.terminal {
			t.Errorf("%d and then %d: terminal is %v: %v", c.first, c.second, !c.terminal, err)
		}
		srv.Close()
	}
}

func TestOwn(t *testing.T) {
	c := NewClient("https://management.example.com/base", nil)
	for address, want := range map[string]string{
		"https://management.example.com/ops/1?v=1": "https://management.example.com/ops/1?v=1",
		"https://MANAGEMENT.example.com:443/ops/1": "https://MANAGEMENT.example.com:443/ops/1",
		"/ops/1":                                      "https://management.example.com/ops/1",
		"http://management.example.com/ops/1":         "",
		"https://management.example.com:8443/ops/1":   "",
		"https://management.example.com.evil.com/":    "",
		"https://management.example.com@evil.com/":    "",
		"https://someone@management.example.com/ops":  "",
		"//evil.com/ops/1":                            "",
		`https://evil.com\@management.example.com/`:   "",
		"https://eastus.management.example.com/ops/1": "",
	} {
		got, err := c.own(address)
		if got != want {
			t.Errorf("%s is %q, want %q (%v)", address, got, want, err)
		}
	}
	if _, err := c.own("//evil.com/"); !errors.Is(err, ErrOtherHost) {
		t.Errorf("got %v", err)
	}
}

func TestRetryAfter(t *testing.T) {
	for header, want := range map[[2]string]time.Duration{
		{"Retry-After", "17"}:          17 * time.Second,
		{"Retry-After-Ms", "20"}:       20 * time.Millisecond,
		{"X-Ms-Retry-After-Ms", "300"}: 300 * time.Millisecond,
		{"Retry-After", "soon"}:        0,
	} {
		if got := RetryAfter(http.Header{header[0]: {header[1]}}); got != want {
			t.Errorf("%v is %s, want %s", header, got, want)
		}
	}
}
