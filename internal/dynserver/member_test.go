package dynserver

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"

	"github.com/ubiquex/ubx-provider-dynamic/internal/restexec"
)

// guarded is a document whose only methods are the two of a policy.
func guarded(api, service, at, get, set, schemas string) string {
	return fmt.Sprintf(`{"name": %q, "rootUrl": "https://%s.googleapis.com/", "servicePath": %q, "schemas": {
	 "Policy": {"type": "object", "properties": {"version": {"type": "integer"}, "etag": {"type": "string"}, "bindings": {"type": "array", "items": {"$ref": "Binding"}}}},
	 "Binding": {"type": "object", "properties": {"role": {"type": "string"}, "members": {"type": "array", "items": {"type": "string"}}, "condition": {"$ref": "Expr"}}},
	 "Expr": {"type": "object", "properties": {"title": {"type": "string"}, "description": {"type": "string"}, "expression": {"type": "string"}}}%s},
	 "resources": {"things": {"methods": {
	  "getIamPolicy": {%s, "parameters": {%s}, "response": {"$ref": "Policy"}},
	  "setIamPolicy": {%s, "response": {"$ref": "Policy"}}}}}}`, api, api, service, schemas, strings.ReplaceAll(get, "{}", at), asksFor(api), strings.ReplaceAll(set, "{}", at))
}

func asksFor(api string) string {
	name := map[string]string{"run": "options.requestedPolicyVersion", "compute": "optionsRequestedPolicyVersion", "storage": "optionsRequestedPolicyVersion"}[api]
	if name == "" {
		return ""
	}
	return fmt.Sprintf(`%q: {"type": "integer", "location": "query"}`, name)
}

const (
	setRequest = `, "SetIamPolicyRequest": {"type": "object", "properties": {"policy": {"$ref": "Policy"}, "updateMask": {"type": "string"}}}`
	getRequest = `, "GetIamPolicyRequest": {"type": "object", "properties": {"options": {"$ref": "GetPolicyOptions"}}}, "GetPolicyOptions": {"type": "object", "properties": {"requestedPolicyVersion": {"type": "integer"}}}`
)

// forms are the ways to a policy.
var forms = []struct {
	name, document, get, set string
	version                  string // in the query of the read, or "body"
	whole                    bool   // the body of a write is the policy
	outdated                 int
	in                       object
}{
	{"run", guarded("run", "", "v2/projects/{projectsId}/services/{servicesId}", `"httpMethod": "GET", "path": "v2/{+resource}:getIamPolicy", "flatPath": "{}:getIamPolicy"`,
		`"httpMethod": "POST", "path": "v2/{+resource}:setIamPolicy", "flatPath": "{}:setIamPolicy", "request": {"$ref": "SetIamPolicyRequest"}`, setRequest),
		"GET /v2/projects/p/services/s:getIamPolicy", "POST /v2/projects/p/services/s:setIamPolicy", "options.requestedPolicyVersion", false, 409, object{"project": "p", "service_id": "s"}},
	{"project", guarded("cloudresourcemanager", "", "v3/projects/{projectsId}", `"httpMethod": "POST", "path": "v3/{+resource}:getIamPolicy", "flatPath": "{}:getIamPolicy", "request": {"$ref": "GetIamPolicyRequest"}`,
		`"httpMethod": "POST", "path": "v3/{+resource}:setIamPolicy", "flatPath": "{}:setIamPolicy", "request": {"$ref": "SetIamPolicyRequest"}`, setRequest+getRequest),
		"POST /v3/projects/p:getIamPolicy", "POST /v3/projects/p:setIamPolicy", "body", false, 409, object{"project_id": "p"}},
	{"compute", guarded("compute", "compute/v1/", "projects/{project}/zones/{zone}/disks/{resource}", `"httpMethod": "GET", "path": "{}/getIamPolicy", "flatPath": "{}/getIamPolicy"`,
		`"httpMethod": "POST", "path": "{}/setIamPolicy", "flatPath": "{}/setIamPolicy", "request": {"$ref": "ZoneSetPolicyRequest"}`, strings.Replace(setRequest, "SetIamPolicyRequest", "ZoneSetPolicyRequest", 1)),
		"GET /projects/p/zones/z/disks/d/getIamPolicy", "POST /projects/p/zones/z/disks/d/setIamPolicy", "optionsRequestedPolicyVersion", false, 412, object{"project": "p", "zone": "z", "disk": "d"}},
	{"storage", guarded("storage", "storage/v1/", "b/{bucket}", `"httpMethod": "GET", "path": "{}/iam"`, `"httpMethod": "PUT", "path": "{}/iam", "request": {"$ref": "Policy"}`, ""),
		"GET /b/b/iam", "PUT /b/b/iam", "optionsRequestedPolicyVersion", true, 412, object{"bucket": "b"}},
	// A POST that takes no body, and has the version in its query.
	{"service account", strings.ReplaceAll(guarded("run", "", "v1/projects/{projectsId}/serviceAccounts/{serviceAccountsId}", `"httpMethod": "POST", "path": "v1/{+resource}:getIamPolicy", "flatPath": "{}:getIamPolicy"`,
		`"httpMethod": "POST", "path": "v1/{+resource}:setIamPolicy", "flatPath": "{}:setIamPolicy", "request": {"$ref": "SetIamPolicyRequest"}`, setRequest), "https://run.", "https://iam."),
		"POST /v1/projects/p/serviceAccounts/a:getIamPolicy", "POST /v1/projects/p/serviceAccounts/a:setIamPolicy", "options.requestedPolicyVersion", false, 409, object{"project": "p", "service_account_id": "a"}},
}

// aPolicy is the API behind one policy, as Google's do it: another etag after each
// write, none with an old one, and no conditions for whoever doesn't ask for them.
type aPolicy struct {
	t       *testing.T
	form    int
	mu      sync.Mutex
	is      object
	etag    int
	reads   int
	writes  int
	refused int
	// before is called with the number of a write before it is done. What it says is done
	// with the request: "" is the write, "lost" is the write with no answer to it, and
	// "broken" no answer and no write. A number is that answer.
	before func(n int) string
}

func onPolicy(t *testing.T, form int, is string) (*api, *aPolicy) {
	t.Helper()
	was := pause
	pause = func(int) time.Duration { return time.Millisecond }
	t.Cleanup(func() { pause = was })
	f := forms[form]
	p := &aPolicy{t: t, form: form, etag: 1}
	if err := json.Unmarshal([]byte(is), &p.is); err != nil {
		t.Fatal(err)
	}
	x := newGoogle(t, f.document)
	srv := httptest.NewServer(p)
	t.Cleanup(srv.Close)
	x.rt.Client = &restexec.Client{HTTPClient: srv.Client(), BaseURL: srv.URL}
	return x, p
}

func (p *aPolicy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	f := forms[p.form]
	raw, _ := io.ReadAll(r.Body)
	w.Header().Set("Content-Type", "application/json")
	no := func(code int, text string) {
		w.WriteHeader(code)
		fmt.Fprintf(w, `{"error": {"code": %d, "message": %q}}`, code, text)
	}
	switch r.Method + " " + r.URL.Path {
	case f.get:
		p.reads++
		asked := r.URL.Query().Get(f.version)
		if f.version == "body" {
			var body struct {
				Options struct{ RequestedPolicyVersion json.Number }
			}
			_ = json.Unmarshal(raw, &body)
			asked = body.Options.RequestedPolicyVersion.String()
		} else if len(raw) > 0 {
			no(400, "the method takes no body")
			return
		}
		p.show(w, asked == "3")
	case f.set:
		p.writes++
		how := ""
		if p.before != nil {
			how = p.before(p.writes)
		}
		var body object
		_ = json.Unmarshal(raw, &body)
		if !f.whole {
			body, _ = body["policy"].(object)
		}
		if body["etag"] != p.tag() {
			p.refused++
			no(f.outdated, "There were concurrent policy changes. Please retry the whole read-modify-write with exponential backoff. ABORTED")
			return
		}
		switch how {
		case "broken":
			panic(http.ErrAbortHandler)
		case "", "lost":
		default:
			var code int
			fmt.Sscan(how, &code)
			no(code, "Service account serviceAccount:x does not exist.")
			return
		}
		if v, _ := body["version"].(float64); v < 3 {
			for _, b := range bindings(body) { // what a write with an old version does to conditions
				delete(b.(object), "condition")
			}
		}
		delete(body, "etag")
		p.is = body
		p.etag++
		if how == "lost" {
			panic(http.ErrAbortHandler)
		}
		p.show(w, true)
	default:
		p.t.Errorf("nobody has %s %s", r.Method, r.URL)
		no(404, "Not found")
	}
}

func (p *aPolicy) tag() string { return fmt.Sprintf("tag%d", p.etag) }

func (p *aPolicy) show(w io.Writer, all bool) {
	out := plain(p.is).(object)
	out["etag"] = p.tag()
	if !all {
		for _, b := range bindings(out) {
			if b := b.(object); b["condition"] != nil {
				delete(b, "condition")
				b["role"] = b["role"].(string) + "_withcond_a1b2"
			}
		}
	}
	_ = json.NewEncoder(w).Encode(out)
}

// gives is that somebody else gives a right, by hand.
func (p *aPolicy) gives(role, who string) {
	p.is["bindings"] = append(bindings(p.is), object{"role": role, "members": []any{who}})
	p.etag++
}

func (p *aPolicy) text() string {
	raw, _ := json.Marshal(p.is)
	return string(raw)
}

// theirs is a policy with what others have in it.
const theirs = `{"version": 3, "kind": "storage#policy", "somethingNew": {"a": [1, 2.50]},
 "auditConfigs": [{"service": "allServices", "auditLogConfigs": [{"logType": "DATA_READ", "exemptedMembers": ["user:eve@example.com"]}]}],
 "bindings": [
  {"role": "roles/viewer", "members": ["user:eve@example.com", "deleted:serviceAccount:app@p.iam.gserviceaccount.com?uid=12"]},
  {"role": "roles/editor", "members": ["group:all@example.com"], "condition": {"title": "until spring", "expression": "request.time < timestamp('2030-01-01T00:00:00Z')"}},
  {"role": "roles/owner", "members": ["user:boss@example.com"], "somethingElse": true}]}`

func right(in object, role, who string, more ...object) object {
	return x(append([]object{in, {"role": role, "member": who}}, more...)...)
}

var atNight = object{"condition": object{"title": "at night", "expression": "request.time.getHours() < 6 && true"}}

// A create puts one member in, and a delete takes it out. Everything else is there
// afterwards as it was before.
func TestTheRestOfAPolicyStays(t *testing.T) {
	for i, f := range forms {
		for name, c := range map[string]struct {
			role string
			more object
		}{
			"a role that nobody has":                {"roles/run.invoker", nil},
			"a role that others have":               {"roles/viewer", nil},
			"a role that is there with a condition": {"roles/editor", nil},
			"a condition":                           {"roles/viewer", atNight},
			"the condition of others":               {"roles/editor", object{"condition": object{"title": "until spring", "expression": "request.time < timestamp('2030-01-01T00:00:00Z')"}}},
		} {
			t.Run(f.name+"/"+name, func(t *testing.T) {
				x, p := onPolicy(t, i, theirs)
				before := p.text()
				mine := right(f.in, c.role, "serviceAccount:app@p.iam.gserviceaccount.com", c.more)
				if x.read(mine) != nil {
					t.Fatal("it is there before it is made")
				}
				state := x.must(nil, mine)
				equal(t, "the state", state, mine)
				equal(t, "what a read shows", x.read(state), mine)
				if p.text() == before {
					t.Fatal("nothing was written")
				}
				x.must(state, nil)
				if x.read(state) != nil {
					t.Error("it is still there")
				}
				if now := p.text(); now != before {
					t.Errorf("the policy is now\n%s, and it was\n%s", now, before)
				}
			})
		}
	}
}

// A binding has a member once, and the one that is made is one binding with everything
// that Google wants.
func TestWhatIsWritten(t *testing.T) {
	x, p := onPolicy(t, 0, `{}`)
	x.must(nil, right(forms[0].in, "roles/run.invoker", "allUsers"))
	if want := `{"bindings":[{"members":["allUsers"],"role":"roles/run.invoker"}]}`; p.text() != want {
		t.Errorf("got %s, want %s", p.text(), want)
	}
	x.must(nil, right(forms[0].in, "roles/run.invoker", "allUsers", atNight))
	if want := `{"bindings":[{"members":["allUsers"],"role":"roles/run.invoker"},{"condition":{"expression":"request.time.getHours() \u003c 6 \u0026\u0026 true","title":"at night"},"members":["allUsers"],"role":"roles/run.invoker"}],"version":3}`; p.text() != want {
		t.Errorf("got %s, want %s", p.text(), want)
	}
}

// Who has the role already got it from somebody else. A destroy later would take it
// away.
func TestARightThatIsThereIsNotCreated(t *testing.T) {
	x, p := onPolicy(t, 1, theirs)
	mine := right(forms[1].in, "roles/viewer", "user:Eve@Example.com")
	_, refused := x.apply(nil, mine)
	for _, want := range []string{"is in the policy already", "adopt it", `{"member":"user:Eve@Example.com","project_id":"p","role":"roles/viewer"}`} {
		if !strings.Contains(refused, want) {
			t.Errorf("%q doesn't have %q", refused, want)
		}
	}
	if !x.marked || p.writes > 0 {
		t.Errorf("%d writes, and the mark is %t", p.writes, x.marked)
	}
	equal(t, "what is adopted", x.read(mine), mine)

	// The same role with a condition, and with another one, is another right.
	cond := right(forms[1].in, "roles/viewer", "user:eve@example.com", atNight)
	x.must(nil, cond)
	other := right(forms[1].in, "roles/viewer", "user:eve@example.com", object{"condition": x.with(atNight["condition"].(object), object{"description": "for the night shift"})})
	if x.read(other) != nil {
		t.Error("a condition with another description is taken for this one")
	}
}

// What is gone already needs no delete.
func TestARightThatIsGone(t *testing.T) {
	x, p := onPolicy(t, 2, theirs)
	mine := right(forms[2].in, "roles/run.invoker", "allUsers")
	x.must(mine, nil)
	if p.writes > 0 {
		t.Errorf("%d writes for nothing", p.writes)
	}
	x.whole = true
	x.script(map[string][]says{"GET /projects/p/zones/z/disks/d/getIamPolicy": {{404, nil, `{"error": {"message": "No disk d"}}`}}})
	x.must(mine, nil) // the disk is gone, and its policy with it
	if x.read(mine) != nil {
		t.Error("a right on a disk that is gone is there")
	}
	// The disk can also be too new to be seen. ubx tries again then, if there is no mark.
	if _, refused := x.apply(nil, mine); !strings.Contains(refused, "not found") || x.marked {
		t.Errorf("got %q, and the mark is %t", refused, x.marked)
	}
}

// Ten at once on one policy, and somebody who doesn't know of ubx in between.
func TestTenMembersAtOnce(t *testing.T) {
	for i, f := range forms {
		t.Run(f.name, func(t *testing.T) {
			x, p := onPolicy(t, i, theirs)
			p.before = func(n int) string {
				if n%3 == 1 {
					p.gives("roles/browser", fmt.Sprintf("user:somebody%d@example.com", n))
				}
				return ""
			}
			var wg sync.WaitGroup
			for n := range 10 {
				mine := right(f.in, "roles/viewer", fmt.Sprintf("user:%d@example.com", n))
				req := &tfprotov6.ApplyResourceChangeRequest{TypeName: x.rt.TypeName, PriorState: x.value(nil), PlannedState: x.value(mine)}
				wg.Go(func() {
					resp, err := x.s.ApplyResourceChange(t.Context(), req)
					if err != nil || len(resp.Diagnostics) > 0 {
						t.Errorf("%d: %v %v", n, err, resp)
					}
				})
			}
			wg.Wait()
			p.before = nil
			for n := range 10 {
				if x.read(right(f.in, "roles/viewer", fmt.Sprintf("user:%d@example.com", n))) == nil {
					t.Errorf("%d isn't there", n)
				}
			}
			if p.refused == 0 || strings.Count(p.text(), "user:somebody") != p.refused {
				t.Errorf("somebody else was in between %d times, and the policy is %s", p.refused, p.text())
			}
			if p.writes != 10+p.refused {
				t.Errorf("%d writes, and %d of them were refused", p.writes, p.refused)
			}
		})
	}
}

// A write without an answer can have done its work. The next read says so, and then the
// member is ours.
func TestAWriteWithoutAnAnswer(t *testing.T) {
	first := func(how string, more ...func()) func(int) string {
		return func(n int) string {
			if n > 1 {
				return ""
			}
			for _, f := range more {
				f()
			}
			return how
		}
	}
	for name, c := range map[string]struct {
		how    string
		writes int
	}{"it was done": {"lost", 1}, "it wasn't done": {"broken", 2}, "the API broke down": {"500", 2}} {
		t.Run(name, func(t *testing.T) {
			x, p := onPolicy(t, 0, theirs)
			before := p.text()
			mine := right(forms[0].in, "roles/viewer", "allUsers")
			p.before = first(c.how)
			state := x.must(nil, mine)
			if p.writes != c.writes {
				t.Errorf("the create has written %d times, want %d", p.writes, c.writes)
			}
			p.writes = 0
			x.must(state, nil)
			if p.writes != c.writes {
				t.Errorf("the delete has written %d times, want %d", p.writes, c.writes)
			}
			if now := p.text(); now != before {
				t.Errorf("the policy is now\n%s, and it was\n%s", now, before)
			}
		})
	}

	// If it never answers nobody knows, and ubx has to look.
	x, p := onPolicy(t, 0, theirs)
	p.before = func(int) string { return "broken" }
	if _, refused := x.apply(nil, right(forms[0].in, "roles/viewer", "allUsers")); !strings.Contains(refused, "nobody knows whether the policy was written") || p.writes != attempts {
		t.Errorf("%d writes, and got %q", p.writes, refused)
	}

	// Somebody else gives the same right between our read and our write. That one isn't
	// ours, because our write was refused.
	x, p = onPolicy(t, 0, theirs)
	p.before = first("", func() { p.gives("roles/browser", "allUsers") })
	if _, refused := x.apply(nil, right(forms[0].in, "roles/browser", "allUsers")); !strings.Contains(refused, "is in the policy already") || x.marked {
		t.Errorf("got %q, and the mark is %t", refused, x.marked)
	}
}

// What the API refuses for good isn't tried again, and its words reach ubx, which
// tries a create again that needs something which isn't there yet.
func TestAWriteThatIsRefused(t *testing.T) {
	x, p := onPolicy(t, 0, theirs)
	p.before = func(int) string { return "400" }
	_, refused := x.apply(nil, right(forms[0].in, "roles/viewer", "serviceAccount:x@p.iam.gserviceaccount.com"))
	if !strings.Contains(refused, "does not exist") || p.writes != 1 || x.marked {
		t.Errorf("%d writes, the mark is %t, and got %q", p.writes, x.marked, refused)
	}

	// Somebody who never stops is too much.
	x, p = onPolicy(t, 3, theirs)
	p.before = func(n int) string { p.gives("roles/browser", fmt.Sprintf("user:%d@example.com", n)); return "" }
	if _, refused := x.apply(nil, right(forms[3].in, "roles/viewer", "allUsers")); !strings.Contains(refused, fmt.Sprintf("tried %d times", attempts)) || p.writes != attempts {
		t.Errorf("%d writes, and got %q", p.writes, refused)
	}
}

func TestHowAMemberIsWritten(t *testing.T) {
	for _, c := range []struct {
		there, mine string
		same        bool
	}{
		{"user:eve@example.com", "user:Eve@Example.com", true},
		{"serviceAccount:App@p.iam.gserviceaccount.com", "serviceAccount:app@p.iam.gserviceaccount.com", true},
		{"group:all@example.com", "group:All@example.com", true},
		{"domain:example.com", "domain:Example.com", true},
		{"deleted:user:eve@example.com?uid=1", "deleted:user:Eve@example.com?uid=1", true},
		{"deleted:user:eve@example.com?uid=1", "deleted:user:eve@example.com?uid=2", false},
		{"deleted:serviceAccount:app@p.iam.gserviceaccount.com?uid=1", "serviceAccount:app@p.iam.gserviceaccount.com", false},
		{"user:eve@example.com", "group:eve@example.com", false},
		{"allUsers", "allAuthenticatedUsers", false},
		{"allUsers", "allUsers", true},
		{"principal://iam.googleapis.com/a/subject/Eve", "principal://iam.googleapis.com/a/subject/eve", false},
		{"projectViewer:p", "projectViewer:p", true},
	} {
		x, p := onPolicy(t, 0, `{}`)
		p.gives("roles/viewer", c.there)
		mine := right(forms[0].in, "roles/viewer", c.mine)
		now := x.read(mine)
		if (now != nil) != c.same {
			t.Errorf("%s is there, and a read of %s says %v", c.there, c.mine, now)
		}
		if c.same {
			equal(t, "what a read shows", now, mine) // not as Google writes it, or that is drift
			x.must(mine, nil)
			if len(bindings(p.is)) > 0 {
				t.Errorf("%s is still there: %s", c.there, p.text())
			}
		}
	}
}

// The short name of a role, and a member that doesn't say what it is, are refused before
// anybody approves them, with the right form.
func TestWhatIsNoRoleAndNoMember(t *testing.T) {
	x, p := onPolicy(t, 0, theirs)
	for _, c := range []struct{ role, who, want string }{
		{"viewer", "allUsers", "Write roles/viewer"},
		{"run.invoker", "allUsers", "projects/{project}/roles/run.invoker"},
		{"projects/p/viewer", "allUsers", "organizations/{organization}/roles/viewer"},
		{"roles/", "allUsers", "roles/{role}"},
		{"roles/viewer", "app@p.iam.gserviceaccount.com", "serviceAccount:app@p.iam.gserviceaccount.com"},
		{"roles/viewer", "?", ""},
		{"?", "viewer", "user:viewer"},
		{"projects/p/roles/mine", "allUsers", ""},
		{"organizations/1/roles/mine", "allAuthenticatedUsers", ""},
	} {
		mine := right(forms[0].in, c.role, c.who)
		valid, err := x.s.ValidateResourceConfig(t.Context(), &tfprotov6.ValidateResourceConfigRequest{TypeName: x.rt.TypeName, Config: x.value(mine)})
		if err != nil {
			t.Fatal(err)
		}
		plan, err := x.s.PlanResourceChange(t.Context(), x.plans(nil, mine))
		if err != nil {
			t.Fatal(err)
		}
		answers := [][]*tfprotov6.Diagnostic{valid.Diagnostics, plan.Diagnostics}
		if c.role != "?" && c.who != "?" && c.want != "" {
			_, refused := x.apply(nil, mine)
			if !x.marked || p.reads > 0 {
				t.Errorf("%s was sent", c.role)
			}
			answers = append(answers, []*tfprotov6.Diagnostic{{Detail: refused}})
		}
		for _, got := range answers {
			if c.want == "" && len(got) > 0 || c.want != "" && (len(got) == 0 || !strings.Contains(got[0].Detail, c.want)) {
				t.Errorf("%s for %s: got %v, want %q", c.role, c.who, got, c.want)
			}
		}
	}
}

// All of it says which right it is, so a change is another one.
func TestARightIsFixed(t *testing.T) {
	x, p := onPolicy(t, 0, theirs)
	mine := right(forms[0].in, "roles/viewer", "allUsers", atNight)
	for _, c := range []object{{"role": "roles/editor"}, {"member": "user:a@example.com"}, {"service_id": "t"}, {"condition": nil}, {"condition": object{"title": "at night", "expression": "true"}}} {
		to := x.with(mine, c)
		if got := x.replaces(mine, to); got == "" {
			t.Errorf("a plan doesn't say that %v is another one", c)
		}
		if _, refused := x.apply(mine, to); !strings.Contains(refused, "a destroy and a create") || !x.marked {
			t.Errorf("%v: got %q", c, refused)
		}
	}
	if p.reads+p.writes > 0 {
		t.Error("something was sent")
	}
	if got := strings.Join(x.rt.IdentityAttrs(), " "); got != "project service_id role member condition.title condition.description condition.expression" {
		t.Errorf("it is found by %s", got)
	}
}

// An object in a bucket has a policy without conditions, and the read can't ask for
// them. If there is one all the same nobody writes.
func TestAPolicyWithoutConditions(t *testing.T) {
	was := forms[3]
	defer func() { forms[3] = was }()
	forms[3].document = strings.Replace(was.document, asksFor("storage"), "", 1)
	x, p := onPolicy(t, 3, theirs)
	if _, has := x.rt.ObjectType.AttributeTypes["condition"]; has {
		t.Error("it has a condition, and nobody could see those of others")
	}
	mine := right(was.in, "roles/browser", "allUsers")
	if _, refused := x.apply(nil, mine); !strings.Contains(refused, "would take it away") || !x.marked || p.writes > 0 {
		t.Errorf("got %q", refused)
	}
	p.is = maps.Clone(p.is)
	p.is["bindings"] = bindings(p.is)[:1]
	x.must(nil, mine)
	x.must(mine, nil)
}

func TestThePathsOfPolicies(t *testing.T) {
	for i, want := range []string{"google_run_service_iam_member", "google_resource_manager_project_iam_member", "google_compute_disk_iam_member", "google_storage_bucket_iam_member", "google_iam_service_account_iam_member"} {
		if x := newGoogle(t, forms[i].document); x.rt.TypeName != want {
			t.Errorf("%s is called %s, want %s", forms[i].name, x.rt.TypeName, want)
		}
	}
	// IAP has one address for everything.
	x := newGoogle(t, strings.NewReplacer("v3/projects/{projectsId}", "v1/{v1Id}", "v3/", "v1/", "cloudresourcemanager", "iap").Replace(forms[1].document))
	x.script(map[string][]says{"POST /v1/projects/1/iap_web/compute/services/2:getIamPolicy": {{200, nil, `{"bindings": [{"role": "roles/iap.httpsResourceAccessor", "members": ["user:eve@example.com"]}]}`}}})
	if x.read(right(object{"resource": "projects/1/iap_web/compute/services/2"}, "roles/iap.httpsResourceAccessor", "user:eve@example.com")) == nil {
		t.Error("the slashes of the resource don't arrive")
	}
}
