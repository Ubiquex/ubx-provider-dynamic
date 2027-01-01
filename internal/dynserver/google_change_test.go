package dynserver

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/ubiquex/ubx-provider-dynamic/internal/restexec"
)

// changing is a document with one thing in it, which has the methods that are
// given. {} in one of them is its place.
func changing(thing, more, methods string) string {
	const at = `"path": "v1/{+name}", "flatPath": "v1/projects/{projectsId}/jobs/{jobsId}"`
	return `{"name": "jobs", "rootUrl": "https://jobs.googleapis.com/", "servicePath": "", "schemas": {
	 "Job": {"type": "object", "properties": {"name": {"type": "string", "description": "Identifier. The name, projects/{project}/jobs/{job}."}, ` + thing + `}},
	 "Empty": {"type": "object", "properties": {}}` + more + `},
	 "resources": {"projects": {"resources": {"jobs": {"methods": {
	  "get": {"httpMethod": "GET", ` + at + `, "response": {"$ref": "Job"}},
	  "create": {"httpMethod": "POST", "path": "v1/{+parent}/jobs", "flatPath": "v1/projects/{projectsId}/jobs", "parameters": {"jobId": {"type": "string", "location": "query"}}, "request": {"$ref": "Job"}, "response": {"$ref": "Job"}},
	  "delete": {"httpMethod": "DELETE", ` + at + `, "response": {"$ref": "Empty"}}, ` + strings.ReplaceAll(methods, "{}", at) + `}}}}}}`
}

const (
	itsThing = `"note": {"type": "string"}, "size": {"type": "integer"}, "etag": {"type": "string"},
	 "template": {"$ref": "Template"}, "ports": {"type": "array", "items": {"$ref": "Port"}}, "labels": {"type": "object", "additionalProperties": {"type": "string"}}`
	itsParts = `, "Template": {"type": "object", "properties": {"image": {"type": "string"}, "timeoutText": {"type": "string"}}}, "Port": {"type": "object", "properties": {"number": {"type": "integer"}}}`

	withMask    = `"patch": {"httpMethod": "PATCH", {}, "parameters": {"updateMask": {"type": "string", "format": "google-fieldmask", "location": "query"}}, "request": {"$ref": "Job"}, "response": {"$ref": "Job"}}`
	withoutMask = `"patch": {"httpMethod": "PATCH", {}, "description": "%s", "request": {"$ref": "Job"}, "response": {"$ref": "Job"}}`
	wholeOnly   = `"update": {"httpMethod": "PUT", {}, "request": {"$ref": "Job"}, "response": {"$ref": "Job"}}`
)

var (
	aJob = object{"project": "p", "job_id": "j", "note": "a", "size": 1, "template": object{"image": "i", "timeout_text": "1s"},
		"ports": []any{object{"number": 1}, object{"number": 2}}, "labels": object{"a": "1", "b": "2"}}
	itsJSON = `{"name": "projects/p/jobs/j", "note": "a", "size": 1, "etag": "\"7\"", "template": {"image": "i", "timeoutText": "1s"}, "ports": [{"number": 1}, {"number": 2}], "labels": {"a": "1", "b": "2"}, "somethingNew": "keep"}`
)

// serves answers each GET with what is there, and each write with the next answer.
// got has the writes.
func (x *api) serves(there *string, answers ...says) (got *[]request) {
	got = &[]request{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		x.mu.Lock()
		defer x.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if r.Method == "GET" {
			fmt.Fprint(w, *there)
			return
		}
		body, _ := io.ReadAll(r.Body)
		x.headers = append(x.headers, r.Header)
		*got = append(*got, request{r.Method, r.URL.RequestURI(), string(body)})
		a := answers[min(len(*got), len(answers))-1]
		w.WriteHeader(a.code)
		fmt.Fprint(w, a.body)
	}))
	x.t.Cleanup(srv.Close)
	x.rt.Client = &restexec.Client{HTTPClient: srv.Client(), BaseURL: srv.URL}
	return got
}

// A change is sent as the API wants to hear it. What nobody changed is only in it
// if the API can't be without that.
func TestWhatAGoogleChangeSends(t *testing.T) {
	note := object{"note": "b"}
	inside := object{"template": object{"image": "new", "timeout_text": "1s"}}
	out := object{"note": nil}
	missing := object{"note": "?"} // what the engine sends for a value that is taken out
	outInside := object{"template": object{"image": "i"}}
	ports := object{"ports": []any{object{"number": 1}}}
	labels := object{"labels": object{"a": "1", "c": "3"}}
	merge := fmt.Sprintf(withoutMask, "This method supports PATCH semantics and uses the JSON merge patch format and processing rules.")
	silent := fmt.Sprintf(withoutMask, "Updates a job.")
	for _, c := range []struct {
		name, methods string
		change        object
		mask, body    string
	}{
		{"mask/one value", withMask, note, "note", `{"note": "b", "etag": "\"7\""}`},
		{"mask/inside an object", withMask, inside, "template.image", `{"template": {"image": "new"}, "etag": "\"7\""}`},
		{"mask/taken out", withMask, out, "note", `{"etag": "\"7\""}`},
		{"mask/taken out by the engine", withMask, missing, "note", `{"etag": "\"7\""}`},
		{"mask/taken out of an object", withMask, outInside, "template.timeoutText", `{"etag": "\"7\""}`},
		{"mask/a list", withMask, ports, "ports", `{"ports": [{"number": 1}], "etag": "\"7\""}`},
		{"mask/a key taken out of a map", withMask, labels, "labels", `{"labels": {"a": "1", "c": "3"}, "etag": "\"7\""}`},
		{"mask/several", withMask, x(note, inside, object{"size": nil}), "note,size,template.image", `{"note": "b", "template": {"image": "new"}, "etag": "\"7\""}`},

		{"merge patch/one value", merge, note, "", `{"note": "b", "etag": "\"7\""}`},
		{"merge patch/inside an object", merge, inside, "", `{"template": {"image": "new"}, "etag": "\"7\""}`},
		{"merge patch/taken out", merge, out, "", `{"note": null, "etag": "\"7\""}`},
		{"merge patch/taken out by the engine", merge, missing, "", `{"note": null, "etag": "\"7\""}`},
		{"merge patch/taken out of an object", merge, outInside, "", `{"template": {"timeoutText": null}, "etag": "\"7\""}`},
		{"merge patch/a list", merge, ports, "", `{"ports": [{"number": 1}], "etag": "\"7\""}`},
		{"merge patch/a key taken out of a map", merge, labels, "", `{"labels": {"a": "1", "b": null, "c": "3"}, "etag": "\"7\""}`},

		{"nothing said/one value", silent, note, "", `{"note": "b", "etag": "\"7\""}`},
		{"nothing said/inside an object", silent, inside, "", `{"template": {"image": "new", "timeoutText": "1s"}, "etag": "\"7\""}`},
		{"nothing said/taken out", silent, out, "", `{"note": null, "etag": "\"7\""}`},
		{"nothing said/a key taken out of a map", silent, labels, "", `{"labels": {"a": "1", "c": "3"}, "etag": "\"7\""}`},

		{"whole/one value", wholeOnly, note, "", strings.Replace(itsJSON, `"note": "a"`, `"note": "b"`, 1)},
		{"whole/taken out", wholeOnly, out, "", strings.Replace(itsJSON, `"note": "a", `, ``, 1)},
		{"whole/taken out by the engine", wholeOnly, missing, "", strings.Replace(itsJSON, `"note": "a", `, ``, 1)},
		{"overwrites/one value", fmt.Sprintf(withoutMask, "This method overwrites the existing Job."), note, "", strings.Replace(itsJSON, `"note": "a"`, `"note": "b"`, 1)},
	} {
		t.Run(c.name, func(t *testing.T) {
			x := newGoogle(t, changing(itsThing, itsParts, c.methods))
			there := itsJSON
			got := x.serves(&there, says{200, nil, itsJSON})
			_, refused := x.apply(aJob, x.with(aJob, c.change))
			if strings.Contains(c.name, "taken out") != strings.HasPrefix(refused, "not taken out") { // the answer still has it
				t.Errorf("got %q", refused)
			}
			if len(*got) != 1 {
				t.Fatalf("the API got %v", *got)
			}
			one := (*got)[0]
			path, query, _ := strings.Cut(one.url, "?")
			q, _ := url.ParseQuery(query)
			want := strings.Replace(c.body, `"name": "projects/p/jobs/j", `, "", 1)
			if path != "/v1/projects/p/jobs/j" || q.Get("updateMask") != c.mask || !sameJSON(one.body, want) {
				t.Errorf("got %s %s\n%s, want the mask %q and\n%s", one.method, one.url, one.body, c.mask, want)
			}
		})
	}
}

func x(of ...object) object {
	out := object{}
	for _, o := range of {
		for k, v := range o {
			out[k] = v
		}
	}
	return out
}

// The API refuses a change of a thing that somebody else has changed meanwhile, and
// the provider does if the change is about just that. An etag that is another one is
// no reason by itself.
func TestSomebodyElseChangedIt(t *testing.T) {
	const later = "It was changed after ubx had read it"
	next := x(aJob, object{"note": "b"})
	for name, c := range map[string]struct {
		there   string
		answer  says
		refused string
		sent    int
	}{
		"something that the change isn't about": {strings.Replace(itsJSON, `"size": 1, "etag": "\"7\""`, `"size": 5, "etag": "\"9\""`, 1), says{200, nil, itsJSON}, "", 1},
		"what the change is about":              {strings.Replace(itsJSON, `"note": "a"`, `"note": "theirs"`, 1), says{}, "note of jobs_project_job isn't what ubx knows any more. Somebody else changed it. Nothing was sent.", 0},
		"between the read and the change":       {itsJSON, says{409, nil, `{"error": {"code": 409, "message": "The etag is old.", "status": "ABORTED"}}`}, later, 1},
		"the same at Compute":                   {itsJSON, says{412, nil, `{"error": {"code": 412, "message": "Supplied fingerprint does not match current metadata fingerprint."}}`}, later, 1},
		"a conflict of another kind":            {itsJSON, says{409, nil, `{"error": {"code": 409, "message": "The job is running."}}`}, "The job is running.", 1},
	} {
		t.Run(name, func(t *testing.T) {
			x := newGoogle(t, changing(itsThing, itsParts, withMask))
			there := c.there
			got := x.serves(&there, c.answer)
			_, refused := x.apply(aJob, next)
			if c.refused != "" && !strings.Contains(refused, strings.ReplaceAll(c.refused, "jobs_project_job", x.rt.TypeName)) || strings.Contains(refused, later) != (c.refused == later) {
				t.Errorf("got %q, want %q", refused, c.refused)
			}
			if strings.Contains(refused, "theirs") {
				t.Errorf("the text has the value in it: %q", refused)
			}
			if len(*got) != c.sent {
				t.Fatalf("the API got %v", *got)
			}
			if c.sent == 1 && c.refused == "" && !strings.Contains((*got)[0].body, `"etag":"\"9\""`) {
				t.Errorf("the etag isn't the one of the last read: %s", (*got)[0].body)
			}
		})
	}
}

// What somebody else changed in the same object stays as they made it, also where a
// request has the object as a whole.
func TestAChangeKeepsWhatSomebodyElseDid(t *testing.T) {
	there := strings.Replace(itsJSON, `"timeoutText": "1s"`, `"timeoutText": "9s"`, 1)
	next := x(aJob, object{"template": object{"image": "new", "timeout_text": "1s"}})
	for name, c := range map[string]struct{ methods, body string }{
		"nothing said": {fmt.Sprintf(withoutMask, "Updates a job."), `{"template": {"image": "new", "timeoutText": "9s"}, "etag": "\"7\""}`},
		"whole":        {wholeOnly, strings.NewReplacer(`"image": "i"`, `"image": "new"`, `"name": "projects/p/jobs/j", `, "").Replace(there)},
	} {
		t.Run(name, func(t *testing.T) {
			x := newGoogle(t, changing(itsThing, itsParts, c.methods))
			got := x.serves(&there, says{200, nil, there})
			if _, refused := x.apply(aJob, next); refused != "" {
				t.Error(refused)
			}
			if len(*got) != 1 || !sameJSON((*got)[0].body, c.body) {
				t.Errorf("the API got %v, want\n%s", *got, c.body)
			}
		})
	}
}

// BigQuery has the etag in a header.
func TestBigQueryHasTheETagInAHeader(t *testing.T) {
	x := newGoogle(t, strings.Replace(changing(itsThing, itsParts, wholeOnly), `"name": "jobs"`, `"name": "bigquery"`, 1))
	there := itsJSON
	x.serves(&there, says{200, nil, itsJSON})
	if _, refused := x.apply(aJob, x.with(aJob, object{"note": "b"})); refused != "" {
		t.Error(refused)
	}
	if len(x.headers) != 1 || x.headers[0].Get("If-Match") != `"7"` {
		t.Errorf("the requests had %v", x.headers)
	}
}

// ofGKE is a cluster that takes one change in a request.
const ofGKE = `{"name": "container", "rootUrl": "https://container.googleapis.com/", "servicePath": "", "schemas": {
 "Cluster": {"type": "object", "properties": {"name": {"type": "string", "description": "The name of this cluster. The name must be unique within this project and location, and can be up to 40 characters."},
  "locations": {"type": "array", "items": {"type": "string"}}, "loggingService": {"type": "string"}, "monitoringService": {"type": "string"}, "resourceLabels": {"type": "object", "additionalProperties": {"type": "string"}}, "etag": {"type": "string"}}},
 "ClusterUpdate": {"type": "object", "properties": {"desiredLocations": {"type": "array", "items": {"type": "string"}}, "desiredLoggingService": {"type": "string"}, "desiredMonitoringService": {"type": "string"}, "etag": {"type": "string"}}},
 "CreateClusterRequest": {"type": "object", "properties": {"cluster": {"$ref": "Cluster"}, "parent": {"type": "string"}}},
 "UpdateClusterRequest": {"type": "object", "properties": {"update": {"$ref": "ClusterUpdate"}, "name": {"type": "string"}}},
 "SetLabelsRequest": {"type": "object", "properties": {"resourceLabels": {"type": "object", "additionalProperties": {"type": "string"}}, "name": {"type": "string"}}},
 "Operation": {"type": "object", "properties": {"name": {"type": "string"}, "status": {"type": "string"}, "error": {"type": "object"}, "targetLink": {"type": "string"}}}},
 "resources": {"projects": {"resources": {"locations": {"resources": {
  "clusters": {"methods": {
   "get": {"httpMethod": "GET", "path": "v1/{+name}", "flatPath": "v1/projects/{projectsId}/locations/{locationsId}/clusters/{clustersId}", "response": {"$ref": "Cluster"}},
   "create": {"httpMethod": "POST", "path": "v1/{+parent}/clusters", "flatPath": "v1/projects/{projectsId}/locations/{locationsId}/clusters", "request": {"$ref": "CreateClusterRequest"}, "response": {"$ref": "Operation"}},
   "update": {"httpMethod": "PUT", "path": "v1/{+name}", "flatPath": "v1/projects/{projectsId}/locations/{locationsId}/clusters/{clustersId}", "request": {"$ref": "UpdateClusterRequest"}, "response": {"$ref": "Operation"}},
   "setResourceLabels": {"httpMethod": "POST", "path": "v1/{+name}:setResourceLabels", "flatPath": "v1/projects/{projectsId}/locations/{locationsId}/clusters/{clustersId}:setResourceLabels", "request": {"$ref": "SetLabelsRequest"}, "response": {"$ref": "Operation"}},
   "delete": {"httpMethod": "DELETE", "path": "v1/{+name}", "flatPath": "v1/projects/{projectsId}/locations/{locationsId}/clusters/{clustersId}", "response": {"$ref": "Operation"}}}},
  "operations": {"methods": {"get": {"httpMethod": "GET", "path": "v1/{+name}", "flatPath": "v1/projects/{projectsId}/locations/{locationsId}/operations/{operationsId}", "response": {"$ref": "Operation"}}}}}}}}}}`

var aCluster = object{"project": "p", "location": "l", "name": "c", "locations": []any{"a"}, "logging_service": "none", "monitoring_service": "none", "resource_labels": object{"a": "1"}}

// One change after the other. If the second one fails, the first one is done all the
// same, and the text says so.
func TestAClusterTakesOneChangeInARequest(t *testing.T) {
	const (
		path = "/v1/projects/p/locations/l/clusters/c"
		done = `{"name": "operation-1", "status": "DONE"}`
	)
	there := `{"name": "c", "locations": ["a"], "loggingService": "none", "monitoringService": "none", "resourceLabels": {"a": "1"}, "etag": "1"}`
	next := x(aCluster, object{"locations": []any{"a", "b"}, "logging_service": "on", "monitoring_service": "on"})
	for name, c := range map[string]struct {
		second  says
		sent    int
		refused string
	}{
		"all three":        {says{200, nil, done}, 3, ""},
		"the second fails": {says{400, nil, `{"error": {"code": 400, "message": "Logging is off."}}`}, 2, "Logging is off."},
		"the second fails at the end of its operation": {says{200, nil, `{"name": "operation-2", "status": "DONE", "error": {"code": 8, "message": "Quota exceeded."}}`}, 2, "Quota exceeded."},
	} {
		t.Run(name, func(t *testing.T) {
			x := newGoogle(t, ofGKE)
			got := x.serves(&there, says{200, nil, done}, c.second, says{200, nil, done})
			_, refused := x.apply(aCluster, next)
			if c.refused != "" && !strings.Contains(refused, c.refused) {
				t.Errorf("got %q", refused)
			}
			if c.refused != "" && !strings.Contains(refused, "Done: locations. Failed: logging_service. Not sent: monitoring_service.") {
				t.Errorf("the text doesn't say what was done: %q", refused)
			}
			want := []request{
				{"PUT", path, `{"update": {"desiredLocations": ["a", "b"], "etag": "1"}}`},
				{"PUT", path, `{"update": {"desiredLoggingService": "on", "etag": "1"}}`},
				{"PUT", path, `{"update": {"desiredMonitoringService": "on", "etag": "1"}}`},
			}[:c.sent]
			x.got = *got
			x.was(want...)
		})
	}
}

// What the ordinary change of an API doesn't take is refused before anything is sent,
// also what it takes. A plan never says "replace" for it, because the API can change
// it, and a cluster would be gone for a label.
func TestWhatAnAPIChangesWithAMethodOfItsOwn(t *testing.T) {
	x := newGoogle(t, ofGKE)
	x.script(nil)
	next := x.with(aCluster, object{"resource_labels": object{"a": "2"}, "logging_service": "on"})
	res, err := x.s.PlanResourceChange(t.Context(), x.plans(aCluster, next))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.RequiresReplace) > 0 || len(res.Diagnostics) == 0 || !strings.Contains(res.Diagnostics[0].Detail, "The API changes resource_labels with a method of its own, setResourceLabels") {
		t.Errorf("the plan says %+v and replaces %v", res.Diagnostics, res.RequiresReplace)
	}
	if _, refused := x.apply(aCluster, next); !strings.Contains(refused, "Nothing was sent") {
		t.Errorf("got %q", refused)
	}
	if _, refused := x.apply(aCluster, x.with(aCluster, object{"logging_service": nil})); !strings.Contains(refused, "logging_service") {
		t.Errorf("a request of GKE has no way to take something out: %q", refused)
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

// The whole thing is sent, and what only the server sets isn't in it, also where the
// document says that in words alone.
func TestAWholeUpdateSendsNothingOfTheServer(t *testing.T) {
	x := newGoogle(t, changing(itsThing+`, "state": {"type": "string", "description": "Output only. The state."}, "parts": {"type": "array", "items": {"$ref": "Part"}}`,
		itsParts+`, "Part": {"type": "object", "properties": {"text": {"type": "string"}, "seenTime": {"type": "string", "description": "Output only. When it was seen."}}}`, wholeOnly))
	there := strings.Replace(itsJSON, `"note"`, `"state": "READY", "parts": [{"text": "a", "seenTime": "t"}], "note"`, 1)
	got := x.serves(&there, says{200, nil, there})
	was := x.with(aJob, object{"state": "OLD", "parts": []any{object{"text": "a", "seen_time": "old"}}})
	x.apply(was, x.with(was, object{"note": "b"}))
	want := strings.NewReplacer(`"name": "projects/p/jobs/j", `, ``, `"note": "a"`, `"parts": [{"text": "a"}], "note": "b"`).Replace(itsJSON)
	if len(*got) != 1 || (*got)[0].method != "PUT" || !sameJSON((*got)[0].body, want) {
		t.Errorf("the API got %v, want %s", *got, want)
	}
}

// The hash of a maintenance policy is GKE's. An undo has the one of before, and the rest
// of the undo goes through. Counted as a change, the hash would stop all of it, because
// only setMaintenancePolicy takes a policy.
func TestTheHashOfAMaintenancePolicyIsNoChange(t *testing.T) {
	with := strings.NewReplacer(`"etag": {"type": "string"}}},
 "ClusterUpdate"`, `"etag": {"type": "string"}, "maintenancePolicy": {"$ref": "MaintenancePolicy"}}},
 "MaintenancePolicy": {"type": "object", "properties": {"resourceVersion": {"type": "string"}, "window": {"type": "object", "properties": {"start": {"type": "string"}}}}},
 "SetMaintenancePolicyRequest": {"type": "object", "properties": {"maintenancePolicy": {"$ref": "MaintenancePolicy"}, "name": {"type": "string"}}},
 "ClusterUpdate"`, `"delete": {"httpMethod": "DELETE"`, `"setMaintenancePolicy": {"httpMethod": "POST", "path": "v1/{+name}:setMaintenancePolicy", "flatPath": "v1/projects/{projectsId}/locations/{locationsId}/clusters/{clustersId}:setMaintenancePolicy", "request": {"$ref": "SetMaintenancePolicyRequest"}, "response": {"$ref": "Operation"}},
   "delete": {"httpMethod": "DELETE"`).Replace(ofGKE)
	g := newGoogle(t, with)
	policy := func(start, hash string) object {
		return object{"resource_version": hash, "window": object{"start": start}}
	}
	there := `{"name": "c", "locations": ["a"], "loggingService": "on", "monitoringService": "none", "resourceLabels": {"a": "1"}, "etag": "1", "maintenancePolicy": {"resourceVersion": "new", "window": {"start": "03:00"}}}`
	got := g.serves(&there, says{200, nil, `{"name": "operation-1", "status": "DONE"}`})
	was := x(aCluster, object{"logging_service": "on", "maintenance_policy": policy("03:00", "new")})
	state, refused := g.apply(was, x(aCluster, object{"maintenance_policy": policy("03:00", "old")}))
	if refused != "" {
		t.Fatal(refused)
	}
	g.got = *got
	g.was(request{"PUT", "/v1/projects/p/locations/l/clusters/c", `{"update": {"desiredLoggingService": "none", "etag": "1"}}`})
	if now := state["maintenance_policy"].(object)["resource_version"]; now != "new" {
		t.Errorf("the state has the hash %v", now)
	}
	g = newGoogle(t, with)
	g.script(nil)
	if _, refused := g.apply(was, x(was, object{"maintenance_policy": policy("05:00", "new")})); !strings.Contains(refused, "setMaintenancePolicy") || len(g.got) > 0 {
		t.Errorf("got %q, and the API got %v", refused, g.got)
	}
}
