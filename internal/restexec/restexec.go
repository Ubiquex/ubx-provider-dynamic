// Package restexec performs the real HTTP calls a resource's CRUD lifecycle
// needs against its own REST API, using resourcemap's own discovered
// paths/methods and wire's own tftypes<->JSON conversion.
//
// Auth is UBI-158 Phase 1's own explicit non-scope ("Auth is Phase 2, stub
// the interface but don't implement auth types yet") -- Client.Authenticator
// is the stub seam: nil in Phase 1 (every request goes out unauthenticated),
// real implementations plug in here without this package's own request-
// building logic changing at all.
package restexec

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Authenticator is Phase 2's own real seam, stubbed here per Phase 1's
// explicit scope: Apply is called on every outgoing request before it's
// sent, real implementations (API key header, bearer token, OAuth2) add
// whatever the real auth type needs. Nil (Phase 1's only real
// implementation, config.Auth.Type always empty) means unauthenticated.
type Authenticator interface {
	Apply(req *http.Request) error
}

// Client performs real HTTP requests against one provider's own base_url.
type Client struct {
	BaseURL       string
	HTTPClient    *http.Client
	Authenticator Authenticator

	// Retry governs transport-level resilience (429/5xx/network-error
	// retries) -- see RetryPolicy's own doc comment for how this differs
	// from ubx core's reconcile-by-query. Zero value (Client constructed
	// as a literal rather than via NewClient) means MaxAttempts<=0, which
	// Do treats as exactly one attempt, no retries -- the safe default for
	// any caller that doesn't explicitly opt in.
	Retry RetryPolicy
}

// NewClient returns a Client with a real, bounded-timeout http.Client --
// never http.DefaultClient, which has no timeout at all and would let a
// hung real API leave ubx's own executor blocked indefinitely (the same
// "retryable vs terminal" discipline docs/executor.md already applies to
// tfplugin providers themselves applies here, one layer further out) --
// and DefaultRetryPolicy already applied, overridable by setting Retry
// directly afterward.
func NewClient(baseURL string, auth Authenticator) *Client {
	return &Client{BaseURL: baseURL, HTTPClient: &http.Client{}, Authenticator: auth, Retry: DefaultRetryPolicy()}
}

// BuildPath substitutes an OpenAPI-style path template's {param} segments
// with real values from params, URL-escaping each one individually (never
// the whole path at once -- a literal "/" inside a param value, e.g. a
// GitHub repo full_name-style identifier, must stay a single path segment's
// own content, not get percent-encoded into %2F and silently change the
// URL's own structure).
func BuildPath(template string, params map[string]string) (string, error) {
	segs := strings.Split(template, "/")
	for i, seg := range segs {
		if strings.HasPrefix(seg, "{") && strings.HasSuffix(seg, "}") {
			name := strings.TrimSuffix(strings.TrimPrefix(seg, "{"), "}")
			val, ok := params[name]
			if !ok || val == "" {
				return "", fmt.Errorf("restexec: missing path parameter %q for %s", name, template)
			}
			segs[i] = url.PathEscape(val)
		}
	}
	return strings.Join(segs, "/"), nil
}

// Do performs one real HTTP request, retrying internally per c.Retry when
// the response (or the attempt itself) signals a transient condition --
// see RetryPolicy's own doc comment. method/path are as doOnce's own; body
// marshals to a JSON request body when non-nil (nil for GET/DELETE, which
// real REST APIs never expect a body on). Returns the decoded JSON
// response body (nil for a 204 No Content, or any real empty body) and the
// real response header set (UBI-158 Phase 3: a Dynamic Provider's own
// async-operation polling needs to read a real header like `Location` to
// find where to poll next, something a plain decoded-JSON-body return
// alone could never carry) -- the caller (dynserver) is responsible for
// converting the body into a tftypes.Value via wire.FromJSON against the
// resource's own schema, and for classifying a non-nil err via
// IsTerminal/IsAmbiguous before deciding how to report it to ubx core.
func (c *Client) Do(ctx context.Context, method, path string, body any) (statusCode int, decoded any, header http.Header, err error) {
	var lastHeader http.Header
	var lastStatus int

	for attempt := 0; attempt < c.Retry.maxAttempts(); attempt++ {
		if attempt > 0 {
			wait := c.Retry.backoff(attempt-1, lastStatus, lastHeader)
			select {
			case <-time.After(wait):
			case <-ctx.Done():
				return 0, nil, nil, fmt.Errorf("restexec: %s %s: %w", method, path, ctx.Err())
			}
		}

		statusCode, decoded, lastHeader, err = c.doOnce(ctx, method, path, body)
		lastStatus = statusCode
		if err == nil {
			return statusCode, decoded, lastHeader, nil
		}
		// statusCode == 0 means the attempt never got a real HTTP response
		// at all (a network-level failure: dial/TLS/reset/timeout) --
		// exactly the kind of transient condition retrying is for, same as
		// a real 5xx. isRetryableStatus alone would treat 0 as "not
		// retryable" (it isn't 408/429/5xx), which would wrongly stop
		// retrying on the most common transient failure shape.
		if statusCode != 0 && !isRetryableStatus(statusCode) {
			return statusCode, decoded, lastHeader, err
		}
	}
	return statusCode, decoded, lastHeader, err
}

// doOnce performs exactly one HTTP attempt -- no retries, no backoff --
// returning the response's own header set alongside the usual
// (statusCode, decoded, err) so Do's own retry loop can consult
// Retry-After/rate-limit headers on a failure. statusCode is 0 for a
// failure that never got a real HTTP response at all (a network-level
// error, distinguishable from a real non-2xx response, which always
// carries a real status code and an *APIError).
func (c *Client) doOnce(ctx context.Context, method, path string, body any) (statusCode int, decoded any, header http.Header, err error) {
	u := strings.TrimSuffix(c.BaseURL, "/") + path

	var reqBody io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return 0, nil, nil, fmt.Errorf("restexec: marshal request body: %w", err)
		}
		reqBody = bytes.NewReader(b)
	}

	req, err := http.NewRequestWithContext(ctx, method, u, reqBody)
	if err != nil {
		return 0, nil, nil, fmt.Errorf("restexec: build request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.Authenticator != nil {
		if err := c.Authenticator.Apply(req); err != nil {
			return 0, nil, nil, fmt.Errorf("restexec: apply auth: %w", err)
		}
	}

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return 0, nil, nil, fmt.Errorf("restexec: %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return resp.StatusCode, nil, resp.Header, fmt.Errorf("restexec: read response body: %w", err)
	}

	if resp.StatusCode >= 400 {
		return resp.StatusCode, nil, resp.Header, &APIError{StatusCode: resp.StatusCode, Method: method, Path: path, Body: string(raw), Header: resp.Header}
	}

	if len(strings.TrimSpace(string(raw))) == 0 {
		return resp.StatusCode, nil, resp.Header, nil
	}

	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var out any
	if err := dec.Decode(&out); err != nil {
		return resp.StatusCode, nil, resp.Header, fmt.Errorf("restexec: decode JSON response: %w", err)
	}
	return resp.StatusCode, out, resp.Header, nil
}

// APIError is a real, non-2xx REST response -- Error() includes the status
// and a truncated body so a Diagnostic built from it is actually
// actionable, not just "request failed." Header is the real response
// header set, kept so Do's own retry loop can read Retry-After/rate-limit
// signals even after wrapping the failure as an error.
type APIError struct {
	StatusCode int
	Method     string
	Path       string
	Body       string
	Header     http.Header
}

func (e *APIError) Error() string {
	body := e.Body
	// An API says here what is wrong. The Status of a Kubernetes API names
	// every field, and the reason comes last.
	const max = 16 << 10
	if len(body) > max {
		body = body[:max] + "...(truncated)"
	}
	return fmt.Sprintf("%s %s: HTTP %d: %s", e.Method, e.Path, e.StatusCode, body)
}

// IsNotFound reports whether err represents a real HTTP 404 --
// ReadResource's own "the resource is genuinely gone" signal.
//
// This is the REST convention, and it is NOT universal. An earlier
// version of this comment claimed it matched "every real provider's own
// not-found convention", and that claim is what produced a real bug:
// CCAPI speaks awsJson1_0, where the HTTP status carries almost nothing
// and the error identity lives in the body's own "__type" field, so a
// missing resource comes back as HTTP 400 with a
// ResourceNotFoundException. This helper never fired for it,
// ReadResource's "gone" branch was unreachable in production, and every
// out-of-band deletion was invisible to ubx on every AWS resource.
//
// Before reusing this for a new API, check what that API actually
// answers rather than assuming 404. Where it differs, write a
// protocol-specific classifier next to that client, as
// ccapi.IsNotFound does, rather than widening this one: a 404 check
// that also accepts other shapes would start matching errors that are
// not not-found for the protocols where 404 IS the convention.
//
// (UBI-252, which is about fixtures being more permissive than the real
// APIs they stand in for. This comment was the other half of the same
// problem: a claim about the real API that nothing verified.)
func IsNotFound(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.StatusCode == 404
}
