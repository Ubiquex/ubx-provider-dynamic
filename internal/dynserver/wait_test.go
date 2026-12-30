package dynserver

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ubiquex/ubx-provider-dynamic/internal/restexec"
)

// disks is a type of Azure whose three writes go on after their answers.
const disks = `{"swagger": "2.0", "host": "management.azure.com", "schemes": ["https"], "info": {"title": "t", "version": "1"},
 "paths": {"/disks/{diskName}": {
  "parameters": [{"name": "diskName", "in": "path", "required": true, "type": "string"}],
  "get": {"responses": {"200": {"description": "", "schema": {"$ref": "#/definitions/Disk"}}}},
  "put": {"x-ms-long-running-operation": true, "parameters": [{"name": "body", "in": "body", "schema": {"$ref": "#/definitions/Disk"}}],
   "responses": {"201": {"description": "", "schema": {"$ref": "#/definitions/Disk"}}, "202": {"description": ""}}},
  "delete": {"x-ms-long-running-operation": true, "responses": {"202": {"description": ""}, "204": {"description": ""}}}}},
 "definitions": {"Disk": {"type": "object", "properties": {"location": {"type": "string"}, "tags": {"type": "object", "additionalProperties": {"type": "string"}},
   "properties": {"type": "object", "properties": {"size": {"type": "integer"},
    "provisioningState": {"type": "string", "readOnly": true, "enum": ["Succeeded", "Failed", "Creating"]}}}}}}}`

// says is one answer of the API: status, headers and body.
type says struct {
	code   int
	header map[string]string
	body   string
}

// script lets the API answer each request with the next of its lines, and the
// last one for good. The keys are the method and the path.
func (x *api) script(lines map[string][]says) {
	n := map[string]int{}
	x.got, x.headers = nil, nil
	srv := httptest.NewServer(x.looked(func(w http.ResponseWriter, r *http.Request) {
		x.mu.Lock()
		defer x.mu.Unlock()
		at := r.Method + " " + r.URL.Path
		x.got = append(x.got, request{r.Method, r.URL.RequestURI(), ""})
		x.headers = append(x.headers, r.Header)
		l := lines[at]
		if len(l) == 0 {
			x.t.Errorf("the API was asked %s", at)
			w.WriteHeader(500)
			return
		}
		a := l[min(n[at], len(l)-1)]
		n[at]++
		if a.code == 0 { // the connection is lost
			c, _, _ := w.(http.Hijacker).Hijack()
			c.Close()
			return
		}
		for k, v := range a.header {
			w.Header().Set(k, strings.ReplaceAll(v, "HOST", "http://"+r.Host))
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(a.code)
		fmt.Fprint(w, a.body)
	}))
	x.t.Cleanup(srv.Close)
	x.rt.Client = &restexec.Client{HTTPClient: srv.Client(), BaseURL: srv.URL, Authenticator: login{}}
}

// login is an authenticator with a key in a header of its own, which Go would
// send along to another host.
type login struct{}

func (login) Apply(r *http.Request) error { r.Header.Set("X-Key", "made-up"); return nil }

func (x *api) asked(what string) (n int) {
	x.mu.Lock()
	defer x.mu.Unlock()
	for _, r := range x.got {
		if r.method+" "+r.url == what {
			n++
		}
	}
	return n
}

const soonAgain = "X-Ms-Retry-After-Ms"

var (
	planned = object{"diskName": "d", "location": "here", "properties": object{"size": 1, "provisioning_state": "?"}}
	is      = func(state string) string {
		return `{"location": "here", "properties": {"size": 1, "provisioningState": "` + state + `"}}`
	}
	async   = map[string]string{"Azure-AsyncOperation": "HOST/ops/1", "Location": "HOST/wrong", soonAgain: "1"}
	loc     = map[string]string{"Location": "HOST/ops/1", soonAgain: "1"}
	quick   = map[string]string{soonAgain: "1"}
	nothing = says{code: 404, body: `{}`}
)

func newDisks(t *testing.T) *api {
	x := newAPI(t, disks)
	x.s.WaitLimit = 2 * time.Second
	return x
}

func TestACreateComesBackWhenItIsDone(t *testing.T) {
	for name, lines := range map[string]map[string][]says{
		"an operation": {
			"PUT /disks/d": {{201, async, is("Creating")}},
			"GET /ops/1":   {{200, quick, `{"status": "InProgress"}`}, {200, quick, `{"status": "Accepted"}`}, {200, nil, `{"status": "Succeeded"}`}},
			"GET /disks/d": {{200, nil, is("Succeeded")}},
		},
		"a location": {
			"PUT /disks/d": {{202, loc, ``}},
			"GET /ops/1":   {{202, map[string]string{"Location": "HOST/ops/2", soonAgain: "1"}, ``}},
			"GET /ops/2":   {{202, quick, ``}, {200, nil, is("Succeeded")}},
			"GET /disks/d": {{200, nil, is("Succeeded")}},
		},
		"the thing itself": {
			"PUT /disks/d": {{201, quick, is("Creating")}},
			"GET /disks/d": {nothing, {200, quick, is("Creating")}, {200, quick, is("Creating")}, {200, nil, is("Succeeded")}},
		},
		"a thing that shows up a moment later": {
			"PUT /disks/d": {{201, async, is("Creating")}},
			"GET /ops/1":   {{200, nil, `{"status": "Succeeded"}`}},
			"GET /disks/d": {nothing, {200, nil, is("Succeeded")}},
		},
		"lost connections on the way": {
			"PUT /disks/d": {{201, async, is("Creating")}},
			"GET /ops/1":   {{}, {503, quick, `away`}, {429, quick, `too much`}, {200, quick, `{"status": "Running"}`}, {}, {200, nil, `{"status": "Succeeded"}`}},
			"GET /disks/d": {{}, {200, nil, is("Succeeded")}},
		},
		"a login that can't see operations": {
			"PUT /disks/d": {{201, async, is("Creating")}},
			"GET /ops/1":   {{403, nil, `no`}},
			"GET /disks/d": {{200, quick, is("Creating")}, {200, nil, is("Succeeded")}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			x := newDisks(t)
			x.script(lines)
			state := x.must(nil, planned)
			if got := state["properties"].(object)["provisioning_state"]; got != "Succeeded" {
				t.Errorf("the state is from an answer on the way: %v", state)
			}
			for at, l := range lines {
				if n := x.asked(at); n < len(l) {
					t.Errorf("%s was asked %d times, want %d", at, n, len(l))
				}
			}
		})
	}
}

func TestAFailedOperationIsAnErrorWithTheTextOfAzure(t *testing.T) {
	const why = `{"status": "Failed", "error": {"code": "SkuNotAvailable", "message": "The size isn't available in this region."}}`
	for name, lines := range map[string]map[string][]says{
		"an operation": {"PUT /disks/d": {{201, async, is("Creating")}}, "GET /ops/1": {{200, quick, `{"status": "InProgress"}`}, {200, nil, why}}},
		"a location":   {"PUT /disks/d": {{202, loc, ``}}, "GET /ops/1": {{202, quick, ``}, {409, nil, why}}},
		"the thing itself": {"PUT /disks/d": {{201, quick, is("Creating")}},
			"GET /disks/d": {{200, nil, `{"location": "here", "properties": {"provisioningState": "Failed"}, "error": {"code": "SkuNotAvailable", "message": "The size isn't available in this region."}}`}}},
	} {
		t.Run(name, func(t *testing.T) {
			x := newDisks(t)
			x.script(lines)
			_, refused := x.apply(nil, planned)
			for _, want := range []string{"create test_disk failed", "SkuNotAvailable", "The size isn't available in this region.", "can still be there"} {
				if !strings.Contains(refused, want) {
					t.Errorf("the error lacks %q: %s", want, refused)
				}
			}
			if strings.Contains(refused, "isn't known") {
				t.Errorf("a failure is reported as an end that isn't known: %s", refused)
			}
		})
	}
}

func TestAnEndThatIsntKnownIsNoFailure(t *testing.T) {
	for name, lines := range map[string]map[string][]says{
		"the API stays away":              {"PUT /disks/d": {{201, async, is("Creating")}}, "GET /ops/1": {{}}},
		"it never ends":                   {"PUT /disks/d": {{201, async, is("Creating")}}, "GET /ops/1": {{200, nil, `{"status": "Running"}`}}},
		"the login has run out":           {"PUT /disks/d": {{201, async, is("Creating")}}, "GET /ops/1": {{401, nil, `no`}}, "GET /disks/d": {{401, nil, `no`}}},
		"nothing says how it went":        {"PUT /disks/d": {{201, async, is("Creating")}}, "GET /ops/1": {{403, nil, `no`}}, "GET /disks/d": {{200, nil, `{"location": "here"}`}}},
		"it is done and there is nothing": {"PUT /disks/d": {{200, nil, ``}}, "GET /disks/d": {nothing}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			x := newDisks(t)
			x.s.WaitLimit = 200 * time.Millisecond
			x.script(lines)
			req := x.creates(planned)
			resp, err := x.s.ApplyResourceChange(t.Context(), req)
			if err == nil || !strings.Contains(err.Error(), "the API took the request, and how it ended isn't known") {
				t.Fatalf("got %v and %v", resp, err)
			}
		})
	}
}

func TestADeleteComesBackWhenItIsDone(t *testing.T) {
	prior := object{"diskName": "d", "location": "here"}
	for name, lines := range map[string]map[string][]says{
		"an operation":     {"DELETE /disks/d": {{202, async, ``}}, "GET /ops/1": {{200, quick, `{"status": "Deleting"}`}, {200, nil, `{"status": "Succeeded"}`}}},
		"a location":       {"DELETE /disks/d": {{202, loc, ``}}, "GET /ops/1": {{202, quick, ``}, {204, nil, ``}}},
		"the thing itself": {"DELETE /disks/d": {{202, nil, ``}}, "GET /disks/d": {{200, quick, is("Succeeded")}, {}, {200, quick, is("Succeeded")}, nothing}},
		"nothing to wait":  {"DELETE /disks/d": {{204, nil, ``}}},
		"it was gone":      {"DELETE /disks/d": {nothing}},
	} {
		t.Run(name, func(t *testing.T) {
			x := newDisks(t)
			x.script(lines)
			if _, refused := x.apply(prior, nil); refused != "" {
				t.Fatal(refused)
			}
			for at, l := range lines {
				if n := x.asked(at); n < len(l) {
					t.Errorf("%s was asked %d times, want %d", at, n, len(l))
				}
			}
		})
	}
	x := newDisks(t)
	x.script(map[string][]says{"DELETE /disks/d": {{202, async, ``}}, "GET /ops/1": {{200, nil, `{"status": "Failed", "error": {"code": "InUse", "message": "A machine has it."}}`}}})
	if _, refused := x.apply(prior, nil); !strings.Contains(refused, "delete test_disk failed: Failed: InUse: A machine has it.") {
		t.Errorf("got %q", refused)
	}
}

// Every request has the login in it, so none may go to another host, whatever an
// answer says.
func TestTheLoginGoesToNoOtherHost(t *testing.T) {
	var elsewhere atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		elsewhere.Add(1)
		t.Errorf("another host was asked %s %s, with the login %q", r.Method, r.URL, r.Header.Get("X-Key"))
		fmt.Fprint(w, `{"status": "Succeeded"}`)
	}))
	defer other.Close()
	to := func(name string) map[string]string {
		return map[string]string{name: other.URL + "/ops/1", soonAgain: "1"}
	}
	for name, lines := range map[string]map[string][]says{
		"Azure-AsyncOperation":    {"PUT /disks/d": {{201, to("Azure-AsyncOperation"), is("Creating")}}},
		"Operation-Location":      {"PUT /disks/d": {{201, to("Operation-Location"), is("Creating")}}},
		"Location":                {"PUT /disks/d": {{202, to("Location"), ``}}},
		"a Location on the way":   {"PUT /disks/d": {{202, loc, ``}}, "GET /ops/1": {{202, to("Location"), ``}}},
		"a redirect":              {"PUT /disks/d": {{307, to("Location"), ``}}},
		"a redirect of the asker": {"PUT /disks/d": {{202, loc, ``}}, "GET /ops/1": {{302, to("Location"), ``}}},
	} {
		x := newDisks(t)
		x.script(lines)
		c := restexec.NewClient(x.rt.Client.BaseURL, login{})
		x.rt.Client = c
		_, refused := x.apply(nil, planned)
		if !strings.Contains(refused, "another host than the API") || !strings.Contains(refused, "Nothing was sent there") {
			t.Errorf("%s: got %q", name, refused)
		}
	}
	if elsewhere.Load() > 0 {
		t.Error("the login went out")
	}
}

// A namespace is there until everything in it is gone, and a thing with
// finalizers until somebody takes them away.
func TestADeleteInKubernetesIsDoneWhenAReadFindsNothing(t *testing.T) {
	const spec = `{"openapi": "3.0.0", "info": {"title": "t", "version": "1"}, "paths": {
	 "/namespaces": {"post": {"requestBody": {"content": {"*/*": {"schema": {"$ref": "#/components/schemas/Namespace"}}}},
	  "responses": {"201": {"description": "", "content": {"application/json": {"schema": {"$ref": "#/components/schemas/Namespace"}}}}}}},
	 "/namespaces/{name}": {"parameters": [{"name": "name", "in": "path", "required": true, "schema": {"type": "string"}}],
	  "get": {"x-kubernetes-action": "get", "responses": {"200": {"description": "", "content": {"application/json": {"schema": {"$ref": "#/components/schemas/Namespace"}}}}}},
	  "delete": {"x-kubernetes-action": "delete", "responses": {"200": {"description": ""}}}}},
	 "components": {"schemas": {"Namespace": {"type": "object", "properties": {"metadata": {"type": "object", "properties": {"name": {"type": "string"}, "uid": {"type": "string"}}}}}}}}`
	there := func(uid string) says { return says{200, quick, `{"metadata": {"name": "a", "uid": "` + uid + `"}}`} }
	for name, reads := range map[string][]says{
		"it ends":                  {there("1"), there("1"), nothing},
		"another one has the name": {there("1"), there("2")},
	} {
		x := newAPI(t, spec)
		x.s.WaitLimit = time.Second
		x.script(map[string][]says{"DELETE /namespaces/a": {{200, nil, `{"status": "Success"}`}}, "GET /namespaces/a": reads})
		if _, refused := x.apply(object{"name": "a", "metadata": object{"name": "a", "uid": "1"}}, nil); refused != "" {
			t.Errorf("%s: %s", name, refused)
		}
		if n := x.asked("GET /namespaces/a"); n != len(reads) {
			t.Errorf("%s: %d reads, want %d", name, n, len(reads))
		}
	}
}

// The API says when to ask again. A minute is longer than this test waits, so
// nobody asks before that.
func TestThePauseThatTheAPIWants(t *testing.T) {
	x := newDisks(t)
	later := map[string]string{"Retry-After": "60"}
	for name, c := range map[string]struct {
		put, op map[string]string
		asked   int
	}{
		"after the write":  {map[string]string{"Location": "HOST/ops/1", "Retry-After": "60"}, quick, 0},
		"after a question": {loc, later, 1},
	} {
		x.script(map[string][]says{"PUT /disks/d": {{201, c.put, is("Creating")}}, "GET /ops/1": {{202, c.op, ""}}, "GET /disks/d": {{200, quick, is("Creating")}}})
		if _, err := x.s.ApplyResourceChange(t.Context(), x.creates(planned)); err == nil || !strings.Contains(err.Error(), "isn't done") {
			t.Errorf("%s: %v", name, err)
		}
		if n := x.asked("GET /ops/1"); n != c.asked {
			t.Errorf("%s: %d questions, want %d", name, n, c.asked)
		}
	}
}
