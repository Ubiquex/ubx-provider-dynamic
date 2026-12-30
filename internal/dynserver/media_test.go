package dynserver

import (
	"strings"
	"testing"
)

// The body has the type that the operation takes, and a null in a PATCH is only
// sent where the type says what it means.
func TestTheTypeOfTheBody(t *testing.T) {
	for _, c := range []struct{ takes, mark, want, body string }{
		{`"application/json"`, "", "application/json", ""},
		{`"*/*"`, "", "application/json", ""},
		{`"application/merge-patch+json"`, "", "application/merge-patch+json", `{"note": null}`},
		{`"application/json", "application/merge-patch+json"`, "", "application/merge-patch+json", `{"note": null}`},
		{`"application/scim+json"`, "", "application/scim+json", ""},
		{`"*/*"`, `"x-kubernetes-action": "patch",`, "application/merge-patch+json", `{"note": null}`},
	} {
		s := thing(`"size": {"type": "integer"}, "note": {"type": "string"}`)
		var content []string
		for _, m := range strings.Split(c.takes, ", ") {
			content = append(content, m+`: {"schema": `+s+`}`)
		}
		ok := `"responses": {"200": {"description": "ok", "content": {"application/json": {"schema": ` + s + `}}}}`
		x := newAPI(t, `{"openapi": "3.0.0", "info": {"title": "t", "version": "1"}, "paths": {"/things/{thing}": {
		  "parameters": [{"name": "thing", "in": "path", "required": true, "schema": {"type": "string"}}],
		  "get": {`+ok+`}, "delete": {"responses": {"200": {"description": "ok"}}},
		  "put": {"x-create": true, "requestBody": {"content": {"text/json": {"schema": {"type": "object", "properties": {"note": {"type": "string"}, "size": {"type": "integer"}}}}}}, `+ok+`},
		  "patch": {`+c.mark+` "requestBody": {"content": {`+strings.Join(content, ", ")+`}}, `+ok+`}}}}`)
		x.answers(200, `{"size": 2, "note": "x"}`).must(object{"thing": "a", "size": 1, "note": "x"}, object{"thing": "a", "size": 2, "note": "x"})
		x.was(request{"PATCH", "/things/a", `{"size": 2}`})
		if got := x.headers[0].Get("Content-Type"); got != c.want {
			t.Errorf("a PATCH that takes %s has the type %s, want %s", c.takes, got, c.want)
		}
		x.answers(200, `{"size": 1}`).must(object{"thing": "a", "size": 1, "note": "x"}, object{"thing": "a", "size": 1})
		if c.body != "" {
			x.was(request{"PATCH", "/things/a", c.body})
		} else if x.got[0].method != "PUT" || x.headers[0].Get("Content-Type") != "text/json" {
			t.Errorf("a PATCH that takes %s: taking something out is %v of the type %s", c.takes, x.got, x.headers[0].Get("Content-Type"))
		}
	}
}
