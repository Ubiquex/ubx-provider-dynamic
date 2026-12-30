package restexec

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// TestMaking is what happens to a POST that makes something: how often it
// arrives, and whether the error says that nothing was made.
func TestMaking(t *testing.T) {
	status := func(code int, header ...string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			if len(header) > 0 {
				w.Header().Set(header[0], header[1])
			}
			w.WriteHeader(code)
		}
	}
	lost := func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }
	half := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "100")
		w.WriteHeader(201)
		w.Write([]byte(`{"id"`))
	}
	made := func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(201); w.Write([]byte(`{"id":1}`)) }
	for name, c := range map[string]struct {
		answers  []http.HandlerFunc // the last one again and again
		arrives  int
		ok, sure bool // it was made, or it surely wasn't
	}{
		"it is made":                            {[]http.HandlerFunc{made}, 1, true, false},
		"the connection is lost":                {[]http.HandlerFunc{lost, made}, 1, false, false},
		"half of an answer":                     {[]http.HandlerFunc{half, made}, 1, false, false},
		"500":                                   {[]http.HandlerFunc{status(500), made}, 1, false, false},
		"502":                                   {[]http.HandlerFunc{status(502), made}, 1, false, false},
		"504":                                   {[]http.HandlerFunc{status(504), made}, 1, false, false},
		"408":                                   {[]http.HandlerFunc{status(408), made}, 1, false, false},
		"503":                                   {[]http.HandlerFunc{status(503), made}, 1, false, false},
		"503 with Retry-After":                  {[]http.HandlerFunc{status(503, "Retry-After", "0"), made}, 2, true, false},
		"503 with Retry-After, again and again": {[]http.HandlerFunc{status(503, "Retry-After", "0")}, 3, false, false},
		"503 with Retry-After, and then it is there": {[]http.HandlerFunc{status(503, "Retry-After", "0"), status(409)}, 2, false, false},
		"429":                      {[]http.HandlerFunc{status(429), made}, 2, true, false},
		"429, again and again":     {[]http.HandlerFunc{status(429)}, 3, false, true},
		"429, and then a 409":      {[]http.HandlerFunc{status(429), status(409)}, 2, false, true},
		"429, and then it is lost": {[]http.HandlerFunc{status(429), lost}, 2, false, false},
		"400":                      {[]http.HandlerFunc{status(400)}, 1, false, true},
	} {
		for how, send := range map[string]func(*Client) error{
			"Send": func(c *Client) error {
				_, _, _, err := c.Send(context.Background(), Call{Method: "POST", Path: "/x", Body: map[string]any{"a": 1}})
				return err
			},
			"DoWithCodec": func(c *Client) error {
				_, _, _, err := c.DoWithCodec(context.Background(), func(ctx context.Context) (*http.Request, error) {
					return http.NewRequestWithContext(ctx, "POST", c.BaseURL+"/x", strings.NewReader("{}"))
				}, func(int, []byte, http.Header) (any, error) { return nil, nil })
				return err
			},
		} {
			t.Run(name+"/"+how, func(t *testing.T) {
				var count atomic.Int32
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
					c.answers[min(int(count.Add(1)), len(c.answers))-1](w, req)
				}))
				defer srv.Close()
				err := send(quick(srv.URL).Making())
				arrives := int(count.Load())
				if arrives != c.arrives || (err == nil) != c.ok || IsTerminal(err) != c.sure {
					t.Errorf("it arrived %d times, and %d are right. The error is %v, and it is sure: %t", arrives, c.arrives, err, IsTerminal(err))
				}
			})
		}
	}
}

func quick(url string) *Client {
	c := NewClient(url, nil)
	c.Retry = RetryPolicy{MaxAttempts: 3, InitialBackoff: time.Millisecond, MaxBackoff: 2 * time.Millisecond, RespectRetryAfter: true}
	return c
}

// TestMakingWithoutAConnection: a request that never left is sent again, and if
// there is no connection in the end, nothing was made.
func TestMakingWithoutAConnection(t *testing.T) {
	arrives := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { arrives++; w.WriteHeader(201) }))
	defer srv.Close()
	c, dials := quick(srv.URL).Making(), 0
	c.HTTPClient.Transport = &http.Transport{DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		if dials++; dials < 3 {
			return nil, errors.New("no way there")
		}
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}}
	if _, _, _, err := c.Do(context.Background(), "POST", "/x", nil); err != nil || arrives != 1 || dials != 3 {
		t.Errorf("%d dials, it arrived %d times: %v", dials, arrives, err)
	}
	dials = -10
	c.HTTPClient.CloseIdleConnections()
	_, _, _, err := c.Do(context.Background(), "POST", "/x", nil)
	if !IsTerminal(err) || !strings.Contains(err.Error(), "nothing was made") || arrives != 1 {
		t.Errorf("it arrived %d times: %v", arrives, err)
	}
	// What doesn't make anything is asked again, and its end isn't known.
	if _, _, _, err := quick("http://127.0.0.1:1").Do(context.Background(), "PATCH", "/x", nil); IsTerminal(err) {
		t.Errorf("sure of a change that nobody saw: %v", err)
	}
}

// TestALostAnswerToAChange: a change is the same one the second time.
func TestALostAnswerToAChange(t *testing.T) {
	arrives := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if arrives++; arrives == 1 {
			panic(http.ErrAbortHandler)
		}
		w.WriteHeader(200)
	}))
	defer srv.Close()
	if _, _, _, err := quick(srv.URL).Do(context.Background(), "PATCH", "/x", map[string]any{}); err != nil || arrives != 2 {
		t.Errorf("it arrived %d times: %v", arrives, err)
	}
}
