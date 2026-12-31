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
	"slices"
	"strings"

	"github.com/ubiquex/ubx-provider-dynamic/internal/hosts"
	"github.com/ubiquex/ubx-provider-dynamic/internal/secret"
)

// Authenticator is Phase 2's own real seam, stubbed here per Phase 1's
// explicit scope: Apply is called on every outgoing request before it's
// sent, real implementations (API key header, bearer token, OAuth2) add
// whatever the real auth type needs. Nil (Phase 1's only real
// implementation, config.Auth.Type always empty) means unauthenticated.
type Authenticator interface {
	Apply(req *http.Request) error
}

// Carrier is an Authenticator that knows how a request reaches the API: the
// certificate of a cluster is in the same file as the login for it. Transport is
// asked after Apply. nil is that it goes as every other.
type Carrier interface {
	Transport() http.RoundTripper
}

// Renewer is an Authenticator whose login can end before its time. Renew gets the
// request that the API refused, and reports whether there is another login now.
type Renewer interface {
	Renew(req *http.Request, no *APIError) bool
}

// Client performs real HTTP requests against one provider's own base_url.
type Client struct {
	BaseURL       string
	HTTPClient    *http.Client
	Authenticator Authenticator
	// Hosts are the ones that a request can go to, see leave.
	Hosts *hosts.Allowed

	// Retry governs transport-level resilience (429/5xx/network-error
	// retries) -- see RetryPolicy's own doc comment for how this differs
	// from ubx core's reconcile-by-query. Zero value (Client constructed
	// as a literal rather than via NewClient) means MaxAttempts<=0, which
	// Do treats as exactly one attempt, no retries -- the safe default for
	// any caller that doesn't explicitly opt in.
	Retry RetryPolicy

	makes bool // see Making
}

// NewClient returns a Client with a real, bounded-timeout http.Client --
// never http.DefaultClient, which has no timeout at all and would let a
// hung real API leave ubx's own executor blocked indefinitely (the same
// "retryable vs terminal" discipline docs/executor.md already applies to
// tfplugin providers themselves applies here, one layer further out) --
// and DefaultRetryPolicy already applied, overridable by setting Retry
// directly afterward.
func NewClient(baseURL string, auth Authenticator) *Client {
	return &Client{BaseURL: baseURL, HTTPClient: &http.Client{CheckRedirect: stay}, Authenticator: auth, Retry: DefaultRetryPolicy()}
}

// BuildPath puts values into the {parameters} of a path template. Each one is
// one part of the path: a slash in it is escaped.
//
// whole has the names of the parameters that are more than one part, like the
// scope of a lock in Azure: "/subscriptions/{id}/resourceGroups/{name}". Their
// slashes stay. With a ".." such a path would lead somewhere else, and a "?" or
// a "#" would end it, so there is no request with one of them.
func BuildPath(template string, params map[string]string, whole ...string) (string, error) {
	segs := strings.Split(template, "/")
	for i, seg := range segs {
		// A method of Google that isn't one of HTTP comes behind the thing: {secret_id}:addVersion.
		seg, verb, own := strings.Cut(seg, "}:")
		if own {
			seg, verb = seg+"}", ":"+verb
		}
		if strings.HasPrefix(seg, "{") && strings.HasSuffix(seg, "}") {
			name := strings.TrimSuffix(strings.TrimPrefix(seg, "{"), "}")
			val, ok := params[name]
			if !ok || val == "" {
				return "", fmt.Errorf("restexec: missing path parameter %q for %s", name, template)
			}
			parts, bad := []string{val}, false
			if slices.Contains(whole, name) {
				// An ID of Azure begins with a slash, and the template has one there.
				parts = strings.Split(strings.Trim(val, "/"), "/")
				bad = strings.Contains(val, "..") || strings.ContainsAny(val, "?#")
			}
			for i, part := range parts {
				bad = bad || part == "" || part == "." || part == ".."
				parts[i] = url.PathEscape(part)
			}
			if bad {
				return "", fmt.Errorf("%q can't be the %s in %s. Nothing was sent", val, name, template)
			}
			segs[i] = strings.Join(parts, "/") + verb
		}
	}
	return strings.Join(segs, "/"), nil
}

// Call is one request to the API.
type Call struct {
	Method string
	// Path is what comes after the BaseURL, with its query. An answer of the API
	// can also name a whole address, for asking how its work goes on. That is
	// Address, and Path isn't used then.
	Path    string
	Address string
	Body    any
	Type    string // of the body, application/json if empty
	Header  map[string]string
	// Worked is the property of the answer that says whether it worked, if this
	// API has one. With false in it an answer is a refusal, also with a 200.
	Worked string
}

// ErrOtherHost is for an address that isn't one of the API. Nothing is sent
// there, because every request has the login in it.
var ErrOtherHost = errors.New("another host than the API")

// Do sends a request with a JSON body, or with none.
func (c *Client) Do(ctx context.Context, method, path string, body any) (statusCode int, decoded any, header http.Header, err error) {
	return c.Send(ctx, Call{Method: method, Path: path, Body: body})
}

// Send sends a request, and again as c.Retry says if the API can't answer now
// or the connection is lost. It gives back the status, the JSON in the answer
// (nil if there is none) and the headers. IsTerminal says of an error whether
// the API refused the request.
func (c *Client) Send(ctx context.Context, call Call) (statusCode int, decoded any, header http.Header, err error) {
	return c.send(ctx, call.Method+" "+call.Path+": ", func() (int, any, http.Header, error) {
		status, decoded, header, err := c.once(ctx, call)
		if says, _ := decoded.(map[string]any); err == nil && call.Worked != "" && says[call.Worked] == false {
			raw, _ := json.Marshal(says)
			return status, nil, header, &APIError{StatusCode: status, Method: call.Method, Path: call.Path, Body: string(raw), Header: header, Refused: true}
		}
		return status, decoded, header, err
	})
}

// own is the address that the API named for the next request, if it is one of
// the API itself.
func (c *Client) own(address string) (string, error) {
	base, err := url.Parse(c.BaseURL)
	if err != nil {
		return "", fmt.Errorf("restexec: the address of the API: %w", err)
	}
	u, err := base.Parse(address)
	if err != nil {
		return "", fmt.Errorf("restexec: the API named an address that isn't one: %w", err)
	}
	if !hosts.Same(base, u) {
		return "", fmt.Errorf("restexec: the API is at %s, and its answer names %s://%s: %w. Nothing was sent there", base.Host, u.Scheme, u.Host, ErrOtherHost)
	}
	return u.String(), nil
}

// leave makes a request ready to go: it looks whether the provider may send to that
// host, and only then puts the login on it. Every request of the program goes
// through here. One that an answer redirects can only go to the same host, see
// stay.
func (c *Client) leave(req *http.Request) error {
	if err := c.Hosts.Check(req.URL); err != nil {
		return &unsent{err}
	}
	if c.Authenticator != nil {
		if err := c.Authenticator.Apply(req); err != nil {
			later, _ := err.(interface{ Later() bool })
			return &unsent{&NoLogin{why: err, Later: later != nil && later.Later()}}
		}
	}
	return nil
}

// Ready looks for the login that a request needs, and sends nothing. A change asks
// for it before it does anything else: what fails here is surely a change that
// nothing was sent for.
func (c *Client) Ready(ctx context.Context) error {
	if c.Authenticator == nil {
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL, nil)
	if err != nil {
		return fmt.Errorf("restexec: the address of the API: %w", err)
	}
	return c.leave(req)
}

// stay refuses a redirect to another host. Go leaves the Authorization header
// out there, but not a key in a header of its own.
func stay(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	if !hosts.Same(via[0].URL, req.URL) {
		return fmt.Errorf("the API is at %s and redirects to %s://%s: %w. Nothing was sent there", via[0].URL.Host, req.URL.Scheme, req.URL.Host, ErrOtherHost)
	}
	return nil
}

// once sends a request once. The status is 0 if there was no answer.
func (c *Client) once(ctx context.Context, call Call) (statusCode int, decoded any, header http.Header, err error) {
	method, path, u := call.Method, call.Path, strings.TrimSuffix(c.BaseURL, "/")+call.Path
	if call.Address != "" {
		if u, err = c.own(call.Address); err != nil {
			return 0, nil, nil, err
		}
		path = call.Address
	}

	var reqBody io.Reader
	if call.Body != nil {
		b, err := json.Marshal(call.Body)
		if err != nil {
			return 0, nil, nil, &unsent{fmt.Errorf("restexec: marshal request body: %w", err)}
		}
		reqBody = bytes.NewReader(b)
	}

	req, err := http.NewRequestWithContext(ctx, method, u, reqBody)
	if err != nil {
		return 0, nil, nil, &unsent{fmt.Errorf("restexec: build request: %w", err)}
	}
	req.Header.Set("Accept", "application/json")
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
		if call.Type != "" {
			req.Header.Set("Content-Type", call.Type)
		}
	}
	for name, v := range call.Header {
		req.Header.Set(name, v)
	}
	if err := c.leave(req); err != nil {
		return 0, nil, nil, err
	}

	resp, err := c.roundTrip(req)
	if err != nil {
		return 0, nil, nil, fmt.Errorf("restexec: %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return resp.StatusCode, nil, resp.Header, fmt.Errorf("restexec: read response body: %w", err)
	}

	if resp.StatusCode >= 400 {
		return resp.StatusCode, nil, resp.Header, c.refused(req, &APIError{StatusCode: resp.StatusCode, Method: method, Path: path, Body: string(raw), Header: resp.Header})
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
	// Unclear is that an attempt before this one had no answer. That one can have
	// done the work, and this is then the API's answer to a second request.
	Unclear bool
	// Refused is that the API said no with a status that says yes.
	Refused bool
	// renewed is that it said no to the login, and there is another one now.
	renewed bool
}

// refused is an answer that says no to a request.
func (c *Client) refused(req *http.Request, no *APIError) *APIError {
	if a, ok := c.Authenticator.(Renewer); ok {
		no.renewed = a.Renew(req, no)
	}
	return no
}

func (e *APIError) Error() string {
	return fmt.Sprintf("%s %s: HTTP %d: %s", e.Method, e.Path, e.StatusCode, e.Text())
}

// Text is what the API said.
func (e *APIError) Text() string {
	body := secret.Hide(e.Body) // before the cut, which could leave half of a login
	// An API says here what is wrong. The Status of a Kubernetes API names
	// every field, and the reason comes last.
	const max = 16 << 10
	if len(body) > max {
		body = body[:max] + "...(truncated)"
	}
	return body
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
