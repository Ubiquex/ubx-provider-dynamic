package dynserver

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/ubiquex/ubx-provider-dynamic/internal/config"
	"github.com/ubiquex/ubx-provider-dynamic/internal/discoverydoc"
	"github.com/ubiquex/ubx-provider-dynamic/internal/restexec"
)

// A discovery document has the methods of a thing together, and an operation is
// a thing too. These have what the documents of Cloud Run, compute and GKE have.
const (
	run = `{"name": "run", "rootUrl": "https://run.googleapis.com/", "servicePath": "", "schemas": {
	 "Service": {"type": "object", "properties": {
	   "name": {"type": "string", "description": "Identifier. The fully qualified name of this Service. Format: projects/{project}/locations/{location}/services/{service_id}"},
	   "uid": {"type": "string", "description": "Output only. Server assigned unique identifier."},
	   "description": {"type": "string"},
	   "ingress": {"type": "string", "description": "Immutable. Made up."}}},
	 "GoogleLongrunningOperation": {"type": "object", "properties": {"name": {"type": "string"}, "done": {"type": "boolean"}, "error": {"type": "object"}, "response": {"type": "object"}}}},
	 "resources": {"projects": {"resources": {"locations": {"resources": {"services": {"methods": {
	   "get": {"httpMethod": "GET", "path": "v2/{+name}", "flatPath": "v2/projects/{projectsId}/locations/{locationsId}/services/{servicesId}", "response": {"$ref": "Service"}},
	   "create": {"httpMethod": "POST", "path": "v2/{+parent}/services", "flatPath": "v2/projects/{projectsId}/locations/{locationsId}/services",
	     "parameters": {"serviceId": {"type": "string", "location": "query"}, "requestId": {"type": "string", "location": "query"}}, "request": {"$ref": "Service"}, "response": {"$ref": "GoogleLongrunningOperation"}},
	   "patch": {"httpMethod": "PATCH", "path": "v2/{+name}", "flatPath": "v2/projects/{projectsId}/locations/{locationsId}/services/{servicesId}", "request": {"$ref": "Service"}, "response": {"$ref": "GoogleLongrunningOperation"}},
	   "delete": {"httpMethod": "DELETE", "path": "v2/{+name}", "flatPath": "v2/projects/{projectsId}/locations/{locationsId}/services/{servicesId}", "response": {"$ref": "GoogleLongrunningOperation"}}}}}}}}}}`

	compute = `{"name": "compute", "rootUrl": "https://compute.googleapis.com/", "servicePath": "compute/v1/", "schemas": {
	 "Disk": {"type": "object", "properties": {
	   "name": {"type": "string", "description": "Name of the resource. Provided by the client when the resource is created."}, "sizeGb": {"type": "string", "format": "int64"}}},
	 "Operation": {"type": "object", "properties": {"name": {"type": "string"}, "status": {"type": "string"}, "error": {"type": "object"}, "targetLink": {"type": "string"}}}},
	 "resources": {
	  "disks": {"methods": {
	   "get": {"httpMethod": "GET", "path": "projects/{project}/zones/{zone}/disks/{disk}", "flatPath": "projects/{project}/zones/{zone}/disks/{disk}", "response": {"$ref": "Disk"}},
	   "insert": {"httpMethod": "POST", "path": "projects/{project}/zones/{zone}/disks", "flatPath": "projects/{project}/zones/{zone}/disks",
	     "parameters": {"requestId": {"type": "string", "location": "query"}}, "request": {"$ref": "Disk"}, "response": {"$ref": "Operation"}},
	   "delete": {"httpMethod": "DELETE", "path": "projects/{project}/zones/{zone}/disks/{disk}", "flatPath": "projects/{project}/zones/{zone}/disks/{disk}", "response": {"$ref": "Operation"}}}},
	  "globalOperations": {"methods": {"get": {"httpMethod": "GET", "path": "projects/{project}/global/operations/{operation}", "flatPath": "projects/{project}/global/operations/{operation}", "response": {"$ref": "Operation"}}}},
	  "zoneOperations": {"methods": {"get": {"httpMethod": "GET", "path": "projects/{project}/zones/{zone}/operations/{operation}", "flatPath": "projects/{project}/zones/{zone}/operations/{operation}", "response": {"$ref": "Operation"}}}}}}`

	gke = `{"name": "container", "rootUrl": "https://container.googleapis.com/", "servicePath": "", "schemas": {
	 "Cluster": {"type": "object", "properties": {"name": {"type": "string", "description": "The name of this cluster. The name must be unique within this project and location, and can be up to 40 characters."}, "description": {"type": "string"}}},
	 "CreateClusterRequest": {"type": "object", "properties": {"cluster": {"$ref": "Cluster"}, "parent": {"type": "string"}, "projectId": {"type": "string", "description": "Deprecated. The project."}}},
	 "Operation": {"type": "object", "properties": {"name": {"type": "string"}, "status": {"type": "string"}, "error": {"type": "object"}, "targetLink": {"type": "string"}}}},
	 "resources": {"projects": {"resources": {"locations": {"resources": {
	  "clusters": {"methods": {
	   "get": {"httpMethod": "GET", "path": "v1/{+name}", "flatPath": "v1/projects/{projectsId}/locations/{locationsId}/clusters/{clustersId}", "response": {"$ref": "Cluster"}},
	   "create": {"httpMethod": "POST", "path": "v1/{+parent}/clusters", "flatPath": "v1/projects/{projectsId}/locations/{locationsId}/clusters", "request": {"$ref": "CreateClusterRequest"}, "response": {"$ref": "Operation"}},
	   "delete": {"httpMethod": "DELETE", "path": "v1/{+name}", "flatPath": "v1/projects/{projectsId}/locations/{locationsId}/clusters/{clustersId}", "response": {"$ref": "Operation"}}}},
	  "operations": {"methods": {"get": {"httpMethod": "GET", "path": "v1/{+name}", "flatPath": "v1/projects/{projectsId}/locations/{locationsId}/operations/{operationsId}", "response": {"$ref": "Operation"}}}}}}}}}}`
)

func newGoogle(t *testing.T, document string) *api {
	t.Helper()
	var d discoverydoc.Document
	if err := json.Unmarshal([]byte(document), &d); err != nil {
		t.Fatal(err)
	}
	doc, err := d.OpenAPI()
	if err != nil {
		t.Fatal(err)
	}
	built, _, err := Build(doc, "test", config.Provider{})
	if err != nil {
		t.Fatal(err)
	}
	if len(built) != 1 {
		t.Fatalf("the document has %d types, want 1", len(built))
	}
	x := &api{t: t, s: &Server{ProviderName: "test", Resources: built, WaitLimit: 2 * time.Second}}
	for _, x.rt = range built {
	}
	return x
}

// kinds are the three kinds of operations: where one asks, what it says while it
// goes on, and at the end.
var googles = []struct {
	name, document, collection, id, ops, on, done, failed string
	thing                                                 object
}{
	{"done", run, "/v2/projects/p/locations/l/services", "s", "/v2/projects/p/locations/l/operations/1",
		`{"name": "projects/p/locations/l/operations/1"}`,
		`{"name": "projects/p/locations/l/operations/1", "done": true, "response": {"name": "projects/p/locations/l/services/s"}}`,
		`{"name": "projects/p/locations/l/operations/1", "done": true, "error": {"code": 8, "message": "Quota exceeded for quota metric 'Services'."}}`,
		object{"project": "p", "location": "l", "service_id": "s", "description": "a"}},
	{"compute", compute, "/projects/p/zones/z/disks", "d", "/projects/p/zones/z/operations/operation-1",
		`{"name": "operation-1", "status": "RUNNING", "progress": 0}`,
		`{"name": "operation-1", "status": "DONE", "targetLink": "https://www.googleapis.com/compute/v1/projects/p/zones/z/disks/d"}`,
		`{"name": "operation-1", "status": "DONE", "error": {"errors": [{"code": "QUOTA_EXCEEDED", "message": "Quota exceeded for quota metric 'Disks'."}]}, "httpErrorStatusCode": 403}`,
		object{"project": "p", "zone": "z", "name": "d", "size_gb": "10"}},
	{"gke", gke, "/v1/projects/p/locations/l/clusters", "c", "/v1/projects/p/locations/l/operations/operation-1",
		`{"name": "operation-1", "status": "PENDING"}`,
		`{"name": "operation-1", "status": "DONE", "targetLink": "https://container.googleapis.com/v1/projects/1/locations/l/clusters/c"}`,
		`{"name": "operation-1", "status": "DONE", "error": {"code": 8, "message": "Quota exceeded for quota metric 'Clusters'."}}`,
		object{"project": "p", "location": "l", "name": "c", "description": "a"}},
}

func TestTheOperationsOfGoogle(t *testing.T) {
	for _, k := range googles {
		item, made := k.collection+"/"+k.id, says{200, nil, `{"description": "a", "sizeGb": "10"}`}
		create, ask, read, remove := "POST "+k.collection, "GET "+k.ops, "GET "+item, "DELETE "+item
		for name, c := range map[string]struct {
			lines   map[string][]says
			deletes bool
			refused string // the text of a failure
			unknown bool
		}{
			"done at once": {lines: map[string][]says{create: {{200, nil, k.done}}, read: {made}}},
			"done after a while, with a lost connection on the way": {lines: map[string][]says{create: {{200, quick, k.on}}, ask: {{200, quick, k.on}, {}, {503, quick, `{}`}, {200, nil, k.done}}, read: {made}}},
			"failed at once":          {lines: map[string][]says{create: {{200, nil, k.failed}}}, refused: "Quota exceeded for quota metric"},
			"failed after a while":    {lines: map[string][]says{create: {{200, quick, k.on}}, ask: {{200, quick, k.on}, {200, nil, k.failed}}}, refused: "Quota exceeded for quota metric"},
			"after the limit":         {lines: map[string][]says{create: {{200, quick, k.on}}, ask: {{200, quick, k.on}}}, unknown: true},
			"one that nobody may see": {lines: map[string][]says{create: {{200, quick, k.on}}, ask: {{403, nil, `{}`}}, read: {made}}, unknown: true},
			"a delete":                {deletes: true, lines: map[string][]says{remove: {{200, quick, k.on}}, ask: {{200, quick, k.on}, {200, nil, k.done}}}},
			"a delete that failed":    {deletes: true, lines: map[string][]says{remove: {{200, quick, k.on}}, ask: {{200, nil, k.failed}}}, refused: "Quota exceeded for quota metric"},
		} {
			t.Run(k.name+"/"+name, func(t *testing.T) {
				x := newGoogle(t, k.document)
				x.script(c.lines)
				x.s.WaitLimit = 300 * time.Millisecond
				var prior, planned object = nil, k.thing
				req := x.creates(k.thing)
				if c.deletes {
					prior, planned = k.thing, nil
				}
				if c.unknown {
					if _, err := x.s.ApplyResourceChange(t.Context(), req); err == nil || !strings.Contains(err.Error(), "how it ended isn't known") {
						t.Errorf("an operation that doesn't end in time isn't an end that nobody knows: %v", err)
					}
					return
				}
				state, refused := x.apply(prior, planned)
				if c.refused == "" && refused != "" || !strings.Contains(refused, c.refused) {
					t.Fatalf("got %q, want %q in it", refused, c.refused)
				}
				for at, l := range c.lines {
					if n := x.asked(at); n < len(l) && !strings.HasPrefix(at, "POST") {
						t.Errorf("%s was asked %d times, want %d", at, n, len(l))
					}
				}
				if refused == "" && !c.deletes && fmt.Sprint(state["description"], state["size_gb"]) != fmt.Sprint(k.thing["description"], k.thing["size_gb"]) {
					t.Errorf("the state isn't from the read: %v", state)
				}
			})
		}
	}
}

// "If you make a request and the server returns an error, you can retry with the
// same request ID", and the server makes no second one. Each create has its own.
func TestARetryOfACreateHasTheSameRequestID(t *testing.T) {
	x := newGoogle(t, run)
	seen := map[string]bool{}
	for range 2 {
		x.script(map[string][]says{
			"POST /v2/projects/p/locations/l/services":  {{}, {500, nil, `{}`}, {200, nil, googles[0].done}},
			"GET /v2/projects/p/locations/l/services/s": {{200, nil, `{}`}},
		})
		x.rt.Client.Retry = restexec.RetryPolicy{MaxAttempts: 3, InitialBackoff: 1, MaxBackoff: 1}
		x.must(nil, googles[0].thing)
		var ids []string
		for _, r := range x.got {
			if r.method == http.MethodPost {
				id := regexp.MustCompile(`requestId=([0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12})`).FindStringSubmatch(r.url)
				if id == nil {
					t.Fatalf("%s has no UUID as its requestId", r.url)
				}
				ids = append(ids, id[1])
			}
		}
		if len(ids) != 3 || ids[0] != ids[1] || ids[1] != ids[2] {
			t.Errorf("three attempts have the IDs %v", ids)
		}
		if seen[ids[0]] {
			t.Error("two creates have the same ID")
		}
		seen[ids[0]] = true
	}

	// Without one, a create that may have worked isn't sent again.
	x = newGoogle(t, gke)
	x.script(map[string][]says{"POST /v1/projects/p/locations/l/clusters": {{500, nil, `{}`}}})
	x.rt.Client.Retry = restexec.RetryPolicy{MaxAttempts: 3, InitialBackoff: 1, MaxBackoff: 1}
	if resp, err := x.s.ApplyResourceChange(t.Context(), x.creates(googles[2].thing)); err == nil || !strings.Contains(err.Error(), "could make a second one") {
		t.Errorf("got %v and %v", resp, err)
	}
	if n := x.asked("POST /v1/projects/p/locations/l/clusters"); n != 1 {
		t.Errorf("it was sent %d times", n)
	}
}

// The user writes the project, the place and the ID, each once, and the request
// has them where the API wants them.
func TestWhatAGoogleCreateSends(t *testing.T) {
	for i, want := range []request{
		{"POST", "/v2/projects/p/locations/l/services?serviceId=s", `{"description": "a"}`},
		{"POST", "/projects/p/zones/z/disks", `{"name": "d", "sizeGb": "10"}`},
		{"POST", "/v1/projects/p/locations/l/clusters", `{"cluster": {"name": "c", "description": "a"}}`},
	} {
		x := newGoogle(t, googles[i].document)
		w, params := x.rt.Create, map[string]string{}
		planned, err := x.creates(googles[i].thing).PlannedState.Unmarshal(x.rt.ObjectType)
		if err != nil {
			t.Fatal(err)
		}
		if params, err = extractStringAttrs(planned, x.rt.CreatePathParams, x.rt.CreatePathParamAttr); err != nil {
			t.Fatal(err)
		}
		path, err := x.rt.address(x.rt.CreatePath, x.rt.CreateOperation, params)
		if err != nil {
			t.Fatal(err)
		}
		body, err := w.body(planned, resolveAttrNames(x.rt.CreatePathParams, x.rt.CreatePathParamAttr))
		if err != nil {
			t.Fatal(err)
		}
		if body, err = x.rt.around(w.op, body, params); err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(body)
		if path != want.url || !sameJSON(string(raw), want.body) {
			t.Errorf("got\n%s %s, want\n%s %s", path, raw, want.url, want.body)
		}
	}
}

// The API can change a service, and this provider can't send that yet. A plan
// that says "replace" would delete it to give it a description.
func TestAChangeThatIsntSentYetReplacesNothing(t *testing.T) {
	x := newGoogle(t, run)
	x.script(nil)
	next := x.with(googles[0].thing, object{"description": "b"})
	res, err := x.s.PlanResourceChange(t.Context(), x.plans(googles[0].thing, next))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.RequiresReplace) > 0 || len(res.Diagnostics) == 0 || !strings.Contains(res.Diagnostics[0].Detail, "The API can change a google_run_service") {
		t.Errorf("the plan says %+v and replaces %v", res.Diagnostics, res.RequiresReplace)
	}
	if _, refused := x.apply(googles[0].thing, next); !strings.Contains(refused, "Nothing was sent") {
		t.Errorf("got %q", refused)
	}
	if len(x.got) > 0 {
		t.Errorf("the API got %v", x.got)
	}
	// The document of the disks here has no way to change one, so there it is right.
	x = newGoogle(t, compute)
	if got := x.replaces(googles[1].thing, x.with(googles[1].thing, object{"size_gb": "20"})); got != "size_gb" {
		t.Errorf("the plan replaces a disk for %q", got)
	}
}
