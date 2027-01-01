// DoWithCodec is Do for an API that isn't "JSON in, JSON out at a path". Cloud
// Control is one: each request is a POST to "/", and a header names the operation.
// The caller writes the request and reads the answer. Repeating, the login and what
// counts as an error are the same as in Do.
package restexec

import (
	"context"
	"fmt"
	"io"
	"net/http"
)

// RequestBuilder builds one real *http.Request for a single attempt --
// called fresh on every retry (a *bytes.Reader-backed body, per net/http's
// own documented behavior, can't be safely reused across sends once
// consumed). ctx is the per-attempt context DoWithCodec's own caller
// supplied to it, already carrying whatever deadline withOperationTimeout
// (dynserver) established.
type RequestBuilder func(ctx context.Context) (*http.Request, error)

// ResponseDecoder decodes one real, successful (status < 400 -- doOnceWithCodec
// already turned a >=400 response into an *APIError before ever calling
// this) HTTP response body into the same generic Go value shape
// encoding/json.Unmarshal-into-any produces (string/float64/bool/
// map[string]any/[]any/nil) -- internal/wire.FromJSON's own real input
// shape.
type ResponseDecoder func(statusCode int, raw []byte, header http.Header) (any, error)

// DoWithCodec is Do's own protocol-generic counterpart, sharing this
// Client's real retry/backoff/auth logic (the loop is in send) while letting build/decode vary per real wire
// protocol. See doOnceWithCodec for the per-attempt mechanics.
func (c *Client) DoWithCodec(ctx context.Context, build RequestBuilder, decode ResponseDecoder) (statusCode int, decoded any, header http.Header, err error) {
	return c.send(ctx, "", func() (int, any, http.Header, error) { return c.doOnceWithCodec(ctx, build, decode) })
}

// doOnceWithCodec performs exactly one attempt -- build the real request,
// apply auth (identical to doOnce's own real Authenticator.Apply call),
// send it, and either wrap a >=400 response as the identical real *APIError
// doOnce produces (so IsNotFound/IsTerminal/classifyRESTError all keep
// working unchanged regardless of which protocol produced the failure) or
// decode a real success body via decode.
func (c *Client) doOnceWithCodec(ctx context.Context, build RequestBuilder, decode ResponseDecoder) (statusCode int, decoded any, header http.Header, err error) {
	req, err := build(ctx)
	if err != nil {
		return 0, nil, nil, &unsent{fmt.Errorf("restexec: build request: %w", err)}
	}
	if err := c.leave(req); err != nil {
		return 0, nil, nil, err
	}

	resp, err := c.roundTrip(req)
	if err != nil {
		return 0, nil, nil, fmt.Errorf("restexec: %s %s: %w", req.Method, req.URL.Path, err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return resp.StatusCode, nil, resp.Header, fmt.Errorf("restexec: read response body: %w", err)
	}

	if resp.StatusCode >= 400 {
		return resp.StatusCode, nil, resp.Header, c.refused(req, &APIError{StatusCode: resp.StatusCode, Method: req.Method, Path: req.URL.Path, Body: string(raw), Header: resp.Header})
	}

	decoded, err = decode(resp.StatusCode, raw, resp.Header)
	if err != nil {
		return resp.StatusCode, nil, resp.Header, fmt.Errorf("restexec: decode response: %w", err)
	}
	return resp.StatusCode, decoded, resp.Header, nil
}
