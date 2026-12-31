package restexec

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptrace"
	"sync/atomic"
	"time"

	"github.com/ubiquex/ubx-provider-dynamic/internal/hosts"
)

// Making is c for a request that makes a new thing each time it arrives. It is
// sent again only if it surely did nothing: there was no connection, or the API
// said to come back later, with a 429 or with a 503 that has a Retry-After.
// Everything else can be the lost answer to a request that did its work, and a
// second one makes a second thing that nobody knows of.
func (c *Client) Making() *Client {
	out := *c
	out.makes = true
	return &out
}

// Undone is the error of a Making request that surely did nothing.
type Undone struct{ why error }

func (e *Undone) Error() string { return "nothing was made: " + e.why.Error() }
func (e *Undone) Unwrap() error { return e.why }

// unsent is that a request never left: there was no connection for it, or no
// login.
type unsent struct{ why error }

func (e *unsent) Error() string { return e.why.Error() }
func (e *unsent) Unwrap() error { return e.why }

// NoLogin is that there is no login for a request, so it never left.
type NoLogin struct {
	why error
	// Later is that there can be one in a moment: who gives it had no answer.
	Later bool
	// Unclear is as in APIError: an attempt before this one can have done the work.
	Unclear bool
}

func (e *NoLogin) Error() string { return e.why.Error() }
func (e *NoLogin) Unwrap() error { return e.why }

// send does a request, and again as c.Retry says if the API can't answer now or
// the connection is lost.
func (c *Client) send(ctx context.Context, what string, once func() (int, any, http.Header, error)) (status int, decoded any, header http.Header, err error) {
	unclear := false // an attempt before this one can have done the work
	for attempt := 0; attempt < c.Retry.maxAttempts(); attempt++ {
		if attempt > 0 {
			select {
			case <-time.After(c.Retry.backoff(attempt-1, status, header)):
			case <-ctx.Done():
				return 0, nil, nil, c.undone(unclear, fmt.Errorf("restexec: %s%w", what, ctx.Err()))
			}
		}
		status, decoded, header, err = once()
		// An API that doesn't take the login has done nothing. With a new one the
		// request goes out once more, also if it makes something.
		if no := new(APIError); errors.As(err, &no) && no.renewed {
			status, decoded, header, err = once()
		}
		if err == nil {
			return status, decoded, header, nil
		}
		// No status is a failure of the network, which can be gone in a moment.
		var refused *APIError
		if errors.As(err, &refused) {
			refused.Unclear = unclear
		}
		var nobody *NoLogin
		if errors.As(err, &nobody) {
			nobody.Unclear = unclear
			if !nobody.Later {
				return 0, nil, nil, c.undone(unclear, err)
			}
		}
		if errors.Is(err, ErrOtherHost) || errors.Is(err, hosts.ErrNotDeclared) || status != 0 && !isRetryableStatus(status) || refused != nil && refused.Refused {
			return status, decoded, header, err
		}
		var none *unsent
		nothing := errors.As(err, &none) || status == http.StatusTooManyRequests
		unclear = unclear || !nothing
		later := status == http.StatusServiceUnavailable && header.Get("Retry-After") != ""
		if c.makes && !nothing && !later {
			return status, decoded, header, err
		}
	}
	return status, decoded, header, c.undone(unclear, err)
}

func (c *Client) undone(unclear bool, err error) error {
	if c.makes && !unclear {
		return &Undone{err}
	}
	return err
}

// roundTrip sends a request once. An error says whether there was a connection
// for it.
func (c *Client) roundTrip(req *http.Request) (*http.Response, error) {
	var connected atomic.Bool
	trace := &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { connected.Store(true) }}
	client := c.HTTPClient
	if a, ok := c.Authenticator.(Carrier); ok {
		if through := a.Transport(); through != nil {
			own := *client
			own.Transport = through
			client = &own
		}
	}
	resp, err := client.Do(req.WithContext(httptrace.WithClientTrace(req.Context(), trace)))
	if err != nil && !connected.Load() {
		return nil, &unsent{err}
	}
	return resp, err
}
