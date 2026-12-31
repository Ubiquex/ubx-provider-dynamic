package standin

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// ofChanges has a thing for each way that Google has for a change.
var ofChanges = func() string {
	thing := func(name, methods string) string {
		at := `"path": "v1/{+name}", "flatPath": "v1/projects/{projectsId}/` + name + `/{` + name + `Id}", "parameters": {"name": {"type": "string", "location": "path"}}`
		return `"` + name + `": {"methods": {
		 "get": {"httpMethod": "GET", ` + at + `, "response": {"$ref": "Job"}},
		 "create": {"httpMethod": "POST", "path": "v1/{+parent}/` + name + `", "flatPath": "v1/projects/{projectsId}/` + name + `", "parameters": {"parent": {"type": "string", "location": "path"}, "` + strings.TrimSuffix(name, "s") + `Id": {"type": "string", "location": "query"}}, "request": {"$ref": "Job"}, "response": {"$ref": "Job"}},
		 "delete": {"httpMethod": "DELETE", ` + at + `, "response": {"$ref": "Empty"}},
		 ` + strings.ReplaceAll(methods, "{}", at) + `}}`
	}
	const masked = `"path": "v1/{+name}", "flatPath": "v1/projects/{projectsId}/masks/{masksId}", "parameters": {"name": {"type": "string", "location": "path"}, "updateMask": {"type": "string", "location": "query"}}`
	const job = `"request": {"$ref": "Job"}, "response": {"$ref": "Job"}}`
	return `{"name": "jobs", "rootUrl": "https://jobs.googleapis.com/", "servicePath": "", "schemas": {
	 "Job": {"type": "object", "properties": {"name": {"type": "string", "description": "Identifier. The resource name."}, "etag": {"type": "string"},
	  "note": {"type": "string"}, "size": {"type": "integer", "description": "Required. The size."}, "state": {"type": "string", "description": "Output only. The state."}, "place": {"type": "string", "description": "Immutable. The place."},
	  "template": {"$ref": "Template"}, "ports": {"type": "array", "items": {"$ref": "Template"}}, "labels": {"type": "object", "additionalProperties": {"type": "string"}}}},
	 "Template": {"type": "object", "properties": {"image": {"type": "string"}, "timeoutText": {"type": "string"}}},
	 "Pool": {"type": "object", "properties": {"nodeVersion": {"type": "string"}, "imageType": {"type": "string"}, "note": {"type": "string"}, "place": {"type": "string"}, "etag": {"type": "string"}}},
	 "Empty": {"type": "object", "properties": {}}},
	 "resources": {"projects": {"resources": {` + strings.Join([]string{
		thing("masks", `"patch": {"httpMethod": "PATCH", `+masked+`, "description": "Updates a job.", `+job),
		thing("merges", `"patch": {"httpMethod": "PATCH", {}, "description": "This method supports JSON merge patch.", `+job),
		thing("silents", `"patch": {"httpMethod": "PATCH", {}, "description": "Updates a job.", `+job),
		thing("onlies", `"patch": {"httpMethod": "PATCH", {}, "description": "Updates a job with JSON merge patch. Only `+"`note`"+` can be updated.", `+job),
		thing("pools", `"update": {"httpMethod": "PUT", {}, "request": {"$ref": "Pool"}, "response": {"$ref": "Job"}}`),
		thing("wholes", `"update": {"httpMethod": "PUT", {}, `+job),
	}, ",") + `}}}}`
}()

func TestGoogleIsStrictAboutChanges(t *testing.T) {
	spec, err := ReadDiscovery([]byte(ofChanges))
	if err != nil {
		t.Fatal(err)
	}
	const made = `{"note": "a", "size": 1, "place": "here", "template": {"image": "i", "timeoutText": "1s"}, "labels": {"a": "1", "b": "2"}}`
	for _, c := range []struct {
		does, method, path, body string
		status                   int
		reason                   Reason
		answer                   string // what the thing has afterwards
	}{
		{"a change", "PATCH", "masks/j?updateMask=note", `{"note": "b", ETAG}`, 200, "", `"note":"b"`},
		{"a change without the etag", "PATCH", "masks/j?updateMask=note", `{"note": "b"}`, 400, Header, ""},
		{"a change with an old etag", "PATCH", "masks/j?updateMask=note", `{"note": "b", "etag": "old"}`, 409, Header, `"note":"a"`},
		{"no mask", "PATCH", "masks/j", `{"note": "b", ETAG}`, 400, Query, ""},
		{"a value that the mask doesn't have", "PATCH", "masks/j?updateMask=note", `{"note": "b", "template": {"image": "n"}, ETAG}`, 400, Unsent, ""},
		{"a name of the mask that isn't there", "PATCH", "masks/j?updateMask=colour", `{ETAG}`, 400, Unknown, ""},
		{"a name of the mask in other letters", "PATCH", "masks/j?updateMask=template.timeout_text", `{ETAG}`, 400, Names, ""},
		{"a path into a list", "PATCH", "masks/j?updateMask=ports.image", `{ETAG}`, 400, Unknown, ""},
		{"a path into a map", "PATCH", "masks/j?updateMask=labels.a", `{ETAG}`, 400, Unknown, ""},
		{"what only the API sets", "PATCH", "masks/j?updateMask=state", `{ETAG}`, 400, ReadOnly, ""},
		{"what is fixed", "PATCH", "masks/j?updateMask=place", `{"place": "there", ETAG}`, 400, Fixed, ""},
		{"what has to be there, taken out", "PATCH", "masks/j?updateMask=size", `{ETAG}`, 400, Missing, ""},
		{"something inside, taken out", "PATCH", "masks/j?updateMask=template.timeoutText", `{ETAG}`, 200, "", `"template":{"image":"i"}`},

		{"a merge", "PATCH", "merges/j", `{"size": 1, "template": {"timeoutText": null}, "labels": {"b": null, "c": "3"}, ETAG}`, 200, "", `"labels":{"a":"1","c":"3"}`},
		{"a merge that keeps the rest", "PATCH", "merges/j", `{"size": 1, "template": {"image": "n"}, ETAG}`, 200, "", `"template":{"image":"n","timeoutText":"1s"}`},
		{"what the method changes", "PATCH", "onlies/j", `{"size": 1, "note": "b", ETAG}`, 200, "", `"note":"b"`},
		{"what the method doesn't change", "PATCH", "onlies/j", `{"size": 1, "labels": {"a": "2"}, ETAG}`, 400, Fixed, ""},
		{"one change for GKE", "PUT", "pools/j", `{"note": "b", ETAG}`, 200, "", `"note":"b"`},
		{"two changes for GKE", "PUT", "pools/j", `{"note": "b", "place": "there", ETAG}`, 400, Other, `"note":"a"`},
		{"a silent one with a null", "PATCH", "silents/j", `{"size": 1, "note": null, ETAG}`, 200, "", `"note":"a"`},
		{"a silent one takes an object as a whole", "PATCH", "silents/j", `{"size": 1, "labels": {"c": "3"}, ETAG}`, 200, "", `"labels":{"c":"3"}`},
		{"a whole one that forgets something", "PUT", "wholes/j", `{"size": 1, "place": "here", ETAG}`, 200, "", `{"etag":"\"1\"","name":"projects/p/wholes/j","place":"here","ports"`},
		{"a merge without what has to be there", "PATCH", "merges/j", `{"note": "b", ETAG}`, 400, Missing, ""},
		{"a whole one without what has to be there", "PUT", "wholes/j", `{"note": "b", ETAG}`, 400, Missing, ""},
	} {
		t.Run(c.does, func(t *testing.T) {
			s := New(spec)
			srv := httptest.NewServer(s)
			defer srv.Close()
			do := func(method, path, body string) (int, string) {
				req, _ := http.NewRequest(method, srv.URL+"/v1/projects/p/"+path, strings.NewReader(body))
				if body != "" {
					req.Header.Set("Content-Type", "application/json")
				}
				res, err := http.DefaultClient.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				defer res.Body.Close()
				raw, _ := io.ReadAll(res.Body)
				return res.StatusCode, string(raw)
			}
			kind, _, _ := strings.Cut(c.path, "/")
			if status, said := do("POST", kind+"?"+strings.TrimSuffix(kind, "s")+"Id=j", made); status != 200 {
				t.Fatalf("the create is %d %s", status, said)
			}
			_, now := do("GET", kind+"/j", "")
			_, etag, _ := strings.Cut(now, `"etag":`)
			etag = `"etag": ` + etag[:strings.IndexAny(etag, ",}")]
			status, said := do(c.method, c.path, strings.Replace(c.body, "ETAG", etag, 1))
			log := s.Log()
			if last := log[len(log)-1]; status != c.status || last.Reason != c.reason {
				t.Errorf("got %d, %q and %s, want %d and %q", status, last.Reason, said, c.status, c.reason)
			}
			if _, now := do("GET", kind+"/j", ""); !strings.Contains(now, c.answer) {
				t.Errorf("the thing is %s, want %s", now, c.answer)
			}
		})
	}
}
