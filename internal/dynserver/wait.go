package dynserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/ubiquex/ubx-provider-dynamic/internal/discoverydoc"
	"github.com/ubiquex/ubx-provider-dynamic/internal/names"
	"github.com/ubiquex/ubx-provider-dynamic/internal/resourcemap"
	"github.com/ubiquex/ubx-provider-dynamic/internal/restexec"
	"github.com/ubiquex/ubx-provider-dynamic/internal/wait"
)

// answer is what the API said to a write that it took.
type answer struct {
	op     *openapi3.Operation
	status int
	body   any
	header http.Header
	// params are the values for the path that it was sent to.
	params map[string]string
}

// goesOn says whether the work can still go on after the answer. Azure marks an
// operation that answers before its work is done, and everywhere else 202 means
// that "the request has been accepted for processing, but the processing has not
// been completed" (RFC 9110, 15.3.3).
func (a answer) goesOn() bool {
	if a.work() != nil {
		return true
	}
	marked, _ := a.op.Extensions["x-ms-long-running-operation"].(bool)
	where, _ := a.follow()
	return marked || a.status == http.StatusAccepted || where != ""
}

// follow is the address that says how the work goes on, and whether what is
// there is a document with a status in it. An answer can have more than one:
// "First, look for Azure-AsyncOperation. If Azure-AsyncOperation isn't one of
// the header values, then look for Location".
// https://learn.microsoft.com/azure/azure-resource-manager/management/async-operations
//
// Other APIs name the thing itself in the Location of a 201, so it counts only
// with a mark or a 202.
func (a answer) follow() (address string, status bool) {
	if a.work() != nil {
		return a.workAt(), true
	}
	for _, name := range []string{"Azure-AsyncOperation", "Operation-Location"} {
		if v := a.header.Get(name); v != "" {
			return v, true
		}
	}
	marked, _ := a.op.Extensions["x-ms-long-running-operation"].(bool)
	if marked || a.status == http.StatusAccepted {
		return a.header.Get("Location"), false
	}
	return "", false
}

// unsaid is that nothing in the answer, and nothing in the spec, says how one
// finds out that the work is done.
func (a answer) unsaid() bool {
	marked, _ := a.op.Extensions["x-ms-long-running-operation"].(bool)
	where, _ := a.follow()
	return a.status == http.StatusAccepted && !marked && where == ""
}

// after is the state after a create or an update. If the work went on after the
// answer, or if the answer has nothing in it, the state comes from a read.
func (s *Server) after(ctx context.Context, rt *ResourceType, a answer, verb string, planned tftypes.Value, had map[string]any) (tftypes.Value, []*tfprotov6.Diagnostic, error) {
	var v tftypes.Value
	var err error
	creates := verb == "create"
	var id string
	if rt.given != nil {
		if id = rt.idIn(a); id == "" && creates && !a.goesOn() {
			return v, nil, rt.lostID(a)
		}
		if id != "" {
			// A change can give a thing another one: the slug of a team comes
			// from its name.
			if planned, err = rt.given.put(planned, id); err != nil {
				return v, nil, err
			}
		}
	}
	thing := rt.thingIn(a.op, a.body)
	if a.goesOn() || thing == nil || !rt.places[a.op].thing {
		now, id, diags, err := s.there(ctx, rt, a, creates, planned, had)
		if err != nil || diags != nil {
			return v, diags, err
		}
		v = *now
		if id != "" {
			if planned, err = rt.given.put(planned, id); err != nil {
				return v, nil, err
			}
		}
	} else if v, err = valueFromResponse(thing, rt, had); err != nil && creates {
		return v, nil, rt.unread(planned, fmt.Errorf("decode create response: %w", err))
	} else if err != nil {
		return v, diagError("decode "+verb+" response", err.Error()), nil
	}
	if v, err = applyNormalizers(v, rt.Drift.Normalize); err != nil {
		return v, diagError("normalize "+verb+" result", err.Error()), nil
	}
	if v, err = mergeCarryForward(v, planned, carryForwardFields(rt)); err == nil {
		v, err = rt.keepOwn(v, planned)
	}
	if err != nil {
		return v, diagError("merge "+verb+" result", err.Error()), nil
	}
	return v, nil, nil
}

// failure is that the API took a write, and the work then failed.
type failure struct{ text string }

func (f failure) Error() string { return f.text }

// errUnsaid is that nothing says any more how the work goes on.
type errUnsaid struct{ why error }

func (e errUnsaid) Error() string { return e.why.Error() }
func (e errUnsaid) Unwrap() error { return e.why }

// ended waits for the end of the work, as far as the API has an address for
// asking. known is that it said so. If it isn't, the thing itself has to say it.
// result is the answer that the write has at its end, if there is one.
func (s *Server) ended(ctx context.Context, rt *ResourceType, a answer) (known bool, result any, err error) {
	if a.work() != nil {
		return s.worked(ctx, rt, a)
	}
	address, status := a.follow()
	if address == "" {
		return false, nil, nil
	}
	err = s.until(ctx, a.header, func() (bool, http.Header, error) {
		code, body, header, err := rt.ask(ctx, nil, restexec.Call{Method: "GET", Address: address})
		var refused *restexec.APIError
		var nobody *restexec.NoLogin
		switch {
		case err == nil:
		case errors.As(err, &nobody) && restexec.IsTerminal(err):
			return false, nil, err // without a login nobody can look
		case errors.As(err, &refused) && restexec.IsTerminal(err):
			// What comes from a Location is the answer to the write itself, and
			// it can be an error. A login that can't see operations, or has run
			// out, says nothing about the work.
			if !status && code != http.StatusUnauthorized && code != http.StatusForbidden && code != http.StatusNotFound {
				return false, nil, failure{refused.Text()}
			}
			return false, nil, errUnsaid{err}
		case errors.Is(err, restexec.ErrOtherHost):
			return false, nil, err
		default:
			return false, header, nil // the connection, or the API, is away for now
		}
		said := text(body, "status")
		if !status {
			result = body
			said = text(body, "properties", "provisioningState")
			if next := header.Get("Location"); next != "" {
				address = next
			}
			if said == "" {
				return code != http.StatusAccepted, header, nil
			}
		}
		if said == "" {
			return false, nil, errUnsaid{fmt.Errorf("the API has no status at %s", address)}
		}
		if failed(said) {
			return false, nil, failure{whyFailed(said, body)}
		}
		return succeeded(said), header, nil
	})
	var unsaid errUnsaid
	if errors.As(err, &unsaid) {
		return false, nil, nil // the thing itself can still say it
	}
	return err == nil, result, err
}

// until is wait.Until with the pause that the API asks for.
func (s *Server) until(ctx context.Context, header http.Header, ask func() (bool, http.Header, error)) error {
	begun := false
	return wait.Until(ctx, s.WaitLimit, func() (bool, time.Duration, error) {
		if pause := restexec.RetryAfter(header); !begun && pause > 0 {
			begun = true
			return false, pause, nil
		}
		begun = true
		done, header, err := ask()
		return done, restexec.RetryAfter(header), err
	})
}

// ask sends a request that changes nothing, with the time that a read has.
// op is the operation of the spec, if it is one.
func (rt *ResourceType) ask(ctx context.Context, op *openapi3.Operation, call restexec.Call) (int, any, http.Header, error) {
	client, err := rt.requireClient()
	if err != nil {
		return 0, nil, nil, err
	}
	ctx, cancel := withOperationTimeout(ctx, rt.Timeouts.Read)
	defer cancel()
	return rt.send(ctx, client, op, call)
}

// send is one request. If it is a read and the answer says that the thing is
// destroyed, that is the same as finding nothing: a version of a secret of Google
// can be read for ever, and it has no value any more.
func (rt *ResourceType) send(ctx context.Context, client *restexec.Client, op *openapi3.Operation, call restexec.Call) (int, any, http.Header, error) {
	status, body, header, err := client.Send(ctx, rt.call(op, call))
	if err != nil || op == nil || op != rt.ReadOperation {
		return status, body, header, err
	}
	for name, word := range discoverydoc.OwnOf(op).Gone {
		if is := text(body, name); is != "" && (word == "" || is == word) {
			return http.StatusNotFound, nil, header, &restexec.APIError{StatusCode: http.StatusNotFound, Method: call.Method, Path: call.Path, Body: fmt.Sprintf("the API has %s %s for it", name, is)}
		}
	}
	return status, body, header, nil
}

// call is a request with what the spec says about its answer, and with a body if
// it can't be without one. An operation that takes a list gets a list of one.
func (rt *ResourceType) call(op *openapi3.Operation, call restexec.Call) restexec.Call {
	call.Worked = rt.places[op].worked
	if own := discoverydoc.OwnOf(op); own.Method != "" {
		call.Method = own.Method
	}
	if op != nil && rt.Needs[op].empty && call.Body == nil {
		call.Body, call.Type = map[string]any{}, mediaOf(op)
	}
	if call.Body != nil && resourcemap.TakesList(op) {
		call.Body = []any{call.Body}
	}
	return call
}

// there waits until a write is done, and then reads the thing. at is a state
// that has its path. There are three ends: the thing as it is now, the
// diagnostics of a write that failed, and an error for not knowing. id is the
// ID of a new thing, if the API gives one and says it only at the end.
func (s *Server) there(ctx context.Context, rt *ResourceType, a answer, creates bool, at tftypes.Value, had map[string]any) (now *tftypes.Value, id string, diags []*tfprotov6.Diagnostic, err error) {
	what := "change " + rt.TypeName
	if creates {
		what = "create " + rt.TypeName
	}
	fail := func(err error) (*tftypes.Value, string, []*tfprotov6.Diagnostic, error) {
		var f failure
		if !errors.As(err, &f) {
			return nil, "", nil, unknown(what, err)
		}
		if creates {
			f.text += "\nWhat it made until then can still be there."
		}
		return nil, "", diagError(what+" failed", f.text), nil
	}

	known, result, err := s.ended(ctx, rt, a)
	if err != nil {
		return fail(err)
	}
	if rt.given != nil && creates && rt.idIn(a) == "" {
		if where := a.header.Get("Location"); result == nil && known && where != "" {
			// Azure can have a status at one address and the answer at another.
			_, result, _, _ = rt.ask(ctx, nil, restexec.Call{Method: "GET", Address: where})
		}
		if id = rt.given.from(rt, result); id == "" {
			return nil, "", nil, rt.lostID(answer{body: result})
		}
		if at, err = rt.given.put(at, id); err != nil {
			return fail(err)
		}
	}
	params, err := rt.whereIs(at)
	if err != nil {
		return fail(err)
	}
	path, err := rt.address(rt.ReadPath, rt.ReadOperation, params)
	if err != nil {
		return fail(err)
	}
	asked, _ := a.follow()

	var body any
	missing := 0
	err = s.until(ctx, nil, func() (bool, http.Header, error) {
		var header http.Header
		_, body, header, err = rt.ask(ctx, rt.ReadOperation, restexec.Call{Method: "GET", Path: path})
		switch {
		case restexec.IsNotFound(err):
			// A new thing can take a moment to show up, and for as long as the
			// work goes on.
			if missing++; creates && (a.goesOn() && !known || missing < soon) {
				return false, header, nil
			}
			return false, nil, errors.New("a read finds nothing")
		case err != nil && restexec.IsTerminal(err):
			return false, nil, err
		case err != nil:
			return false, header, nil
		}
		said := text(body, "properties", "provisioningState")
		switch {
		case known || !a.goesOn() || !rt.says(said):
			if !known && asked != "" {
				return false, nil, errors.New("the API doesn't say how the operation went, and neither does the thing itself")
			}
			return true, nil, nil
		case failed(said):
			return false, nil, failure{whyFailed(said, body)}
		}
		return succeeded(said), header, nil
	})
	if err != nil {
		return fail(err)
	}
	v, err := valueFromResponse(rt.thingIn(rt.ReadOperation, body), rt, had)
	if err != nil && creates {
		return nil, "", nil, rt.unread(at, fmt.Errorf("decode API response: %w", err))
	} else if err != nil {
		return nil, "", diagError("decode API response", err.Error()), nil
	}
	return &v, id, nil, nil
}

// soon is how many reads can find nothing after the API said that a thing is
// made. They are over in a few seconds.
const soon = 6

// gone waits until a delete is done. If the API has no address for asking, that
// is when a read finds nothing, or finds another thing of the same name.
func (s *Server) gone(ctx context.Context, rt *ResourceType, a answer, path string, prior tftypes.Value) ([]*tfprotov6.Diagnostic, error) {
	what := "delete " + rt.TypeName
	fail := func(err error) ([]*tfprotov6.Diagnostic, error) {
		var f failure
		if errors.As(err, &f) {
			return diagError(what+" failed", f.text), nil
		}
		return nil, unknown(what, err)
	}
	known, _, err := s.ended(ctx, rt, a)
	if err != nil {
		return fail(err)
	}
	address, _ := a.follow()
	// Kubernetes marks a thing with finalizers, or one that has to end first,
	// as deleted, and answers. It is gone when all of that is done.
	lingers := a.op.Extensions["x-kubernetes-action"] != nil
	if known || address == "" && a.status != http.StatusAccepted && !lingers {
		return nil, nil
	}
	was, err := names.Object(prior)
	if err != nil {
		return fail(err)
	}
	uid := text(was, "metadata", "uid")
	err = s.until(ctx, nil, func() (bool, http.Header, error) {
		_, body, header, err := rt.ask(ctx, rt.ReadOperation, restexec.Call{Method: "GET", Path: path})
		switch {
		case restexec.IsNotFound(err):
			return true, nil, nil
		case err != nil && restexec.IsTerminal(err):
			return false, nil, err
		case err != nil:
			return false, header, nil
		}
		if now := text(body, "metadata", "uid"); lingers && uid != "" && now != "" && now != uid {
			return true, nil, nil
		}
		if said := text(body, "properties", "provisioningState"); a.goesOn() && rt.says(said) && failed(said) {
			return false, nil, failure{whyFailed(said, body)}
		}
		return false, header, nil
	})
	if err != nil {
		return fail(err)
	}
	return nil, nil
}

// unknown is that the API took a write and the end of it isn't known. It is an
// error and no diagnostic, so that ubx looks for itself and doesn't take it for
// a failure.
func unknown(what string, err error) error {
	return fmt.Errorf("%s: the API took the request, and how it ended isn't known: %w", what, err)
}

// says is whether a provisioningState tells how the work goes: "If no value is
// returned for provisioningState, the operation finished and succeeded". A few
// types have words of their own there, like Provisioned, and those say nothing.
func (rt *ResourceType) says(state string) bool {
	usual := len(rt.states) == 0 || slices.ContainsFunc(rt.states, succeeded)
	return state != "" && (usual || failed(state))
}

func succeeded(state string) bool {
	return strings.EqualFold(state, "Succeeded") || strings.EqualFold(state, "Completed")
}

func failed(state string) bool {
	return strings.EqualFold(state, "Failed") || strings.EqualFold(state, "Canceled") || strings.EqualFold(state, "Cancelled")
}

// whyFailed is the text of Azure for a failed operation: "The error object is
// returned when the status is Failed or Canceled".
func whyFailed(state string, body any) string {
	m, _ := body.(map[string]any)
	if m["error"] == nil {
		return fmt.Sprintf("The API says %s, and not why.", state)
	}
	why, err := json.Marshal(m["error"])
	if message := text(m, "error", "message"); err != nil || message != "" && list(m["error"], "details") == 0 {
		return fmt.Sprintf("%s: %s: %s", state, text(m, "error", "code"), message)
	}
	return state + ": " + string(why)
}

func list(v any, name string) int {
	m, _ := v.(map[string]any)
	l, _ := m[name].([]any)
	return len(l)
}

// text is the string at a path in an answer, or "".
func text(v any, path ...string) string {
	for _, name := range path {
		m, _ := v.(map[string]any)
		v = m[name]
	}
	t, _ := v.(string)
	return t
}
