package standin

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// locks has a type of Azure whose scope is a path in itself, and whose change
// and delete want an If-Match.
const locks = `{"info": {"version": "1"}, "servers": [{"url": "https://management.azure.com"}],
 "paths": {"/{scope}/providers/X/locks/{name}": {
   "parameters": [{"name": "scope", "in": "path", "required": true, "x-ms-skip-url-encoding": true, "schema": {"type": "string"}},
     {"name": "name", "in": "path", "required": true, "schema": {"type": "string"}}],
   "get": {"responses": {"200": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/lock"}}}}}},
   "put": {"requestBody": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/lock"}}}},
     "responses": {"200": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/lock"}}}}}},
   "delete": {"parameters": [{"name": "If-Match", "in": "header", "required": true, "schema": {"type": "string"}}], "responses": {"204": {}}}}},
 "components": {"schemas": {"lock": {"type": "object", "properties": {
   "etag": {"type": "string", "readOnly": true}, "properties": {"type": "object", "properties": {"level": {"type": "string"}}}}}}}}`

func TestTheAddressAndTheETag(t *testing.T) {
	spec, err := Read([]byte(locks))
	if err != nil {
		t.Fatal(err)
	}
	s := New(spec)
	srv := httptest.NewServer(s)
	defer srv.Close()

	const at, body = "/a/b/providers/X/locks/n", `{"properties":{"level":"l"}}`
	for _, c := range []struct {
		does, method, path, header, value, body string
		status                                  int
		reason                                  Reason
		tag                                     string
	}{
		{"a create with the slashes escaped", "PUT", "/a%2Fb/providers/X/locks/n", "", "", body, 400, Path, ""},
		{"a create", "PUT", at, "", "", body, 200, "", ""},
		{"a read", "GET", at, "", "", "", 200, "", `"0"`},
		{"a second create", "PUT", at, "If-None-Match", "*", body, 412, Header, ""},
		{"a read of another scope", "GET", "/a/c/providers/X/locks/n", "", "", "", 404, ID, ""},
		{"a change", "PUT", at, "", "", body, 200, "", ""},
		{"a delete with no ETag", "DELETE", at, "", "", "", 400, Header, ""},
		{"a delete with an old one", "DELETE", at, "If-Match", `"0"`, "", 412, Header, ""},
		{"a read of what is still there", "GET", at, "", "", "", 200, "", `"1"`},
		{"a delete", "DELETE", at, "If-Match", `"1"`, "", 204, "", ""},
		{"a read of what is gone", "GET", at, "", "", "", 404, Gone, ""},
	} {
		req, _ := http.NewRequest(c.method, srv.URL+c.path, strings.NewReader(c.body))
		if req.Header.Set("Content-Type", "application/json"); c.header != "" {
			req.Header.Set(c.header, c.value)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		log := s.Log()
		last := log[len(log)-1]
		if res.StatusCode != c.status || last.Reason != c.reason || c.tag != "" && (res.Header.Get("ETag") != c.tag || !strings.Contains(last.Answer, strings.ReplaceAll(c.tag, `"`, `\"`))) {
			t.Errorf("%s: got %d, %q, ETag %s and %s, want %d, %q and %s", c.does, res.StatusCode, last.Reason, res.Header.Get("ETag"), last.Answer, c.status, c.reason, c.tag)
		}
	}
}
