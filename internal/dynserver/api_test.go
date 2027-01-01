package dynserver

import (
	"cmp"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/ubiquex/ubx-provider-dynamic/internal/config"
	"github.com/ubiquex/ubx-provider-dynamic/internal/openapi"
	"github.com/ubiquex/ubx-provider-dynamic/internal/restexec"
	"github.com/ubiquex/ubx-provider-dynamic/internal/unsent"
	"github.com/ubiquex/ubx-provider-dynamic/internal/wire"
)

type object = map[string]any

// api is a server for the one resource type of a small spec, and the API
// behind it. The API answers with what the test says and keeps what it got.
type api struct {
	t       *testing.T
	s       *Server
	rt      *ResourceType
	mu      sync.Mutex // a lost connection doesn't wait for the handler
	got     []request
	headers []http.Header // of the same requests
	code    int
	body    string // of the next answer
	// looks is that the next read is the one before a create, and whole that the
	// test sees that one too.
	looks, whole bool
	marked       bool
}

type request struct{ method, url, body string }

func newAPI(t *testing.T, spec string) *api {
	t.Helper()
	return newAPIOf(t, "test", spec)
}

func newAPIOf(t *testing.T, provider, spec string) *api {
	t.Helper()
	doc, err := openapi.Parse([]byte(spec), nil)
	if err != nil {
		t.Fatal(err)
	}
	built, _, err := Build(doc, provider, config.Provider{})
	if err != nil {
		t.Fatal(err)
	}
	if len(built) != 1 {
		t.Fatalf("the spec has %d resource types, want 1", len(built))
	}
	x := &api{t: t, s: &Server{ProviderName: provider, Resources: built}, code: 200}
	srv := httptest.NewServer(x.looked(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		x.got = append(x.got, request{r.Method, r.URL.RequestURI(), strings.TrimSpace(string(raw))})
		x.headers = append(x.headers, r.Header)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(x.code)
		_, _ = io.WriteString(w, x.body)
	}))
	t.Cleanup(srv.Close)
	for _, x.rt = range built {
		x.rt.Client = &restexec.Client{HTTPClient: srv.Client(), BaseURL: srv.URL}
	}
	return x
}

// looked answers the read before a create with a PUT, for which nothing is there
// in most tests. taken_test.go is about that read, and does without this.
func (x *api) looked(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if x.looks && r.Method == "GET" {
			x.looks = false
			w.WriteHeader(404)
			return
		}
		next(w, r)
	}
}

// answers sets what the API says to the next requests.
func (x *api) answers(code int, body string) *api {
	x.code, x.body, x.got, x.headers = code, body, nil, nil
	return x
}

// was checks the requests since the last answers.
func (x *api) was(want ...request) {
	x.t.Helper()
	if len(x.got) != len(want) {
		x.t.Fatalf("the API got %v, want %v", x.got, want)
	}
	for i, w := range want {
		g := x.got[i]
		if g.method != w.method || g.url != w.url || !sameJSON(g.body, w.body) {
			x.t.Errorf("the API got\n%s %s %s, want\n%s %s %s", g.method, g.url, g.body, w.method, w.url, w.body)
		}
	}
}

func sameJSON(a, b string) bool {
	var x, y any
	_ = json.Unmarshal([]byte(a), &x)
	_ = json.Unmarshal([]byte(b), &y)
	return reflect.DeepEqual(x, y)
}

// value is o as the provider gets it. "?" is a value that isn't known.
func (x *api) value(o object) *tfprotov6.DynamicValue {
	x.t.Helper()
	v := tftypes.NewValue(x.rt.ObjectType, nil)
	if o != nil {
		attrs := map[string]tftypes.Value{}
		for name, typ := range x.rt.ObjectType.AttributeTypes {
			if o[name] == "?" {
				attrs[name] = tftypes.NewValue(typ, tftypes.UnknownValue)
				continue
			}
			var err error
			if attrs[name], err = wire.FromJSON(plain(o[name]), typ); err != nil {
				x.t.Fatalf("%s: %v", name, err)
			}
		}
		for name := range o {
			if _, ok := attrs[name]; !ok {
				x.t.Fatalf("the type has no attribute %s", name)
			}
		}
		v = tftypes.NewValue(x.rt.ObjectType, attrs)
	}
	dv, err := tfprotov6.NewDynamicValue(x.rt.ObjectType, v)
	if err != nil {
		x.t.Fatal(err)
	}
	return &dv
}

// plain is v as it comes out of JSON.
func plain(v any) any {
	raw, _ := json.Marshal(v)
	d := json.NewDecoder(strings.NewReader(string(raw)))
	d.UseNumber()
	var out any
	_ = d.Decode(&out)
	return out
}

// state is a value from the provider, without what is null.
func (x *api) state(dv *tfprotov6.DynamicValue) object {
	x.t.Helper()
	v, err := dv.Unmarshal(x.rt.ObjectType)
	if err != nil {
		x.t.Fatal(err)
	}
	if v.IsNull() {
		return nil
	}
	raw, err := wire.ToJSON(v)
	if err != nil {
		x.t.Fatal(err)
	}
	return without(plain(raw)).(object)
}

func without(v any) any {
	switch v := v.(type) {
	case object:
		for k, e := range v {
			if e == nil {
				delete(v, k)
			} else {
				v[k] = without(e)
			}
		}
	case []any:
		for i, e := range v {
			v[i] = without(e)
		}
	}
	return v
}

// creates is the request to make planned.
func (x *api) creates(planned object) *tfprotov6.ApplyResourceChangeRequest {
	x.looks = x.rt.CreateMethod == "PUT"
	return &tfprotov6.ApplyResourceChangeRequest{TypeName: x.rt.TypeName, PriorState: x.value(nil), PlannedState: x.value(planned)}
}

// counting counts the requests that make, change or delete something.
type counting struct {
	http.RoundTripper
	writes *atomic.Int32
}

func (c counting) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method != "GET" && !strings.HasSuffix(r.URL.Path, "etIamPolicy") || strings.HasSuffix(r.URL.Path, "setIamPolicy") {
		c.writes.Add(1)
	}
	return cmp.Or(c.RoundTripper, http.DefaultTransport).RoundTrip(r)
}

// apply sends a change and gives back the new state or the text of the refusal. It
// checks what the answer says about the requests: x.marked is that it has the mark
// for "nothing was sent".
func (x *api) apply(prior, planned object) (object, string) {
	x.t.Helper()
	x.looks = prior == nil && x.rt.CreateMethod == "PUT" && !x.whole
	var writes atomic.Int32
	if client := x.rt.Client; client != nil {
		mine, h := *client, http.Client{}
		if client.HTTPClient != nil {
			h = *client.HTTPClient
		}
		h.Transport = counting{h.Transport, &writes}
		mine.HTTPClient, x.rt.Client = &h, &mine
		defer func() { x.rt.Client = client }()
	}
	resp, err := x.s.ApplyResourceChange(context.Background(), &tfprotov6.ApplyResourceChangeRequest{
		TypeName: x.rt.TypeName, PriorState: x.value(prior), PlannedState: x.value(planned), PlannedPrivate: plannedPrivateMarker,
	})
	if err != nil {
		return nil, err.Error()
	}
	x.marked = string(resp.Private) == unsent.Mark
	if x.marked && (len(resp.Diagnostics) == 0 || writes.Load() > 0) || !x.marked && len(resp.Private) > 0 {
		x.t.Errorf("%d requests, %d errors, and Private is %q", writes.Load(), len(resp.Diagnostics), resp.Private)
	}
	if len(resp.Diagnostics) > 0 {
		return nil, resp.Diagnostics[0].Summary + ": " + resp.Diagnostics[0].Detail
	}
	if resp.NewState == nil {
		return nil, ""
	}
	return x.state(resp.NewState), ""
}

func (x *api) must(prior, planned object) object {
	x.t.Helper()
	state, refused := x.apply(prior, planned)
	if refused != "" {
		x.t.Fatal(refused)
	}
	return state
}

func (x *api) read(state object) object {
	x.t.Helper()
	resp, err := x.s.ReadResource(context.Background(), &tfprotov6.ReadResourceRequest{TypeName: x.rt.TypeName, CurrentState: x.value(state)})
	if err != nil {
		x.t.Fatal(err)
	}
	if len(resp.Diagnostics) > 0 {
		x.t.Fatal(resp.Diagnostics[0].Detail)
	}
	if resp.NewState == nil {
		return nil
	}
	return x.state(resp.NewState)
}

// reads is the text of the refusal of a read.
func (x *api) reads(state object) string {
	x.t.Helper()
	resp, err := x.s.ReadResource(context.Background(), &tfprotov6.ReadResourceRequest{TypeName: x.rt.TypeName, CurrentState: x.value(state)})
	if err != nil {
		return err.Error()
	}
	if len(resp.Diagnostics) == 0 {
		return ""
	}
	return resp.Diagnostics[0].Detail
}

func equal(t *testing.T, what string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(plain(got), plain(want)) {
		t.Errorf("%s is\n%v, want\n%v", what, got, want)
	}
}

// with is o with the given attributes in place of its own.
func (x *api) with(o object, more object) object {
	out := object{}
	for k, v := range o {
		out[k] = v
	}
	for k, v := range more {
		out[k] = v
	}
	return out
}
