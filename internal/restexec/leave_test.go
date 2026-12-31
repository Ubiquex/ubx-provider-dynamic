package restexec

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/ubiquex/ubx-provider-dynamic/internal/hosts"
)

type counted struct{ logins atomic.Int32 }

func (c *counted) Apply(req *http.Request) error {
	c.logins.Add(1)
	req.Header.Set("X-Key", "made-up")
	return nil
}

// The login isn't even looked for, and the error says that nothing was sent. Both
// ways of sending go through the same check.
func TestARequestLeavesOnlyToADeclaredHost(t *testing.T) {
	var asked atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked.Add(1) }))
	defer srv.Close()
	for _, declared := range []string{"localhost", "api.example.com"} {
		may, err := hosts.Allow([]string{declared})
		if err != nil {
			t.Fatal(err)
		}
		login := &counted{}
		c := NewClient(srv.URL, login)
		c.Hosts = may
		send := map[string]func() error{
			"Do": func() error { _, _, _, err := c.Do(context.Background(), "POST", "/x", map[string]any{}); return err },
			"DoWithCodec": func() error {
				_, _, _, err := c.DoWithCodec(context.Background(), func(ctx context.Context) (*http.Request, error) {
					return http.NewRequestWithContext(ctx, "POST", srv.URL, nil)
				}, func(int, []byte, http.Header) (any, error) { return nil, nil })
				return err
			},
		}
		for name, f := range send {
			asked.Store(0)
			login.logins.Store(0)
			err := f()
			if declared == "localhost" {
				if err != nil || asked.Load() != 1 || login.logins.Load() != 1 {
					t.Errorf("%s: %v, %d requests", name, err, asked.Load())
				}
				continue
			}
			var none *unsent
			if !errors.Is(err, hosts.ErrNotDeclared) || !errors.As(err, &none) || asked.Load() != 0 || login.logins.Load() != 0 {
				t.Errorf("%s: %v, %d requests, %d logins", name, err, asked.Load(), login.logins.Load())
			}
		}
	}
}
