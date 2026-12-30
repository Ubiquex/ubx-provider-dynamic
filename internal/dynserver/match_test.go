package dynserver

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// matched is a type of Azure whose change and delete require an If-Match.
func matched(t *testing.T) *api {
	s := one(thing(`"size": {"type": "integer"}`), thing(`"size": {"type": "integer"}`),
		thing(`"size": {"type": "integer"}, "etag": {"type": "string", "readOnly": true}`))
	const match = `"parameters": [{"name": "If-Match", "in": "header", "required": true, "schema": {"type": "string"}}], `
	for _, op := range []string{`"patch": {`, `"delete": {`} {
		s = strings.Replace(s, op, op+match, 1)
	}
	return newAPI(t, s)
}

func TestTheETagOfTheLastReadIsSent(t *testing.T) {
	const at = " /things/a"
	small := object{"thing": "a", "size": 1}
	ok := []says{{200, nil, `{"size": 2}`}}
	for _, c := range []struct {
		does, etag string
		read       []says
		want       []string // the requests, each with its If-Match
	}{
		{"the state has it", `"7"`, nil, []string{`"7"`}},
		{"only the header of a read has it", "", []says{{200, map[string]string{"ETag": `W/"8"`}, `{"size": 1}`}}, []string{"", `W/"8"`}},
		{"the body of a read has it", "", []says{{200, nil, `{"size": 1, "etag": "9"}`}}, []string{"", "9"}},
		{"nothing has it", "", []says{{200, nil, `{"size": 1}`}}, []string{"", "*"}},
	} {
		for _, method := range []string{"PATCH", "DELETE"} {
			x := matched(t)
			x.script(map[string][]says{"GET" + at: c.read, method + at: ok})
			was, next := x.with(small, object{}), x.with(small, object{"size": 2})
			if c.etag != "" {
				was["etag"], next["etag"] = c.etag, "?"
			}
			if method == "DELETE" {
				next = nil
			}
			x.must(was, next)
			var got []string
			for _, h := range x.headers {
				got = append(got, h.Get("If-Match"))
			}
			if !slices.Equal(got, c.want) {
				t.Errorf("%s, %s: the If-Match of each request is %q, want %q", c.does, method, got, c.want)
			}
		}
	}

	// The create doesn't want one.
	x := matched(t)
	x.answers(200, `{"size": 1}`).must(nil, small)
	if got := x.headers[0].Get("If-Match"); got != "" {
		t.Errorf("the create has If-Match %s", got)
	}
	x.rt.Needs[x.rt.CreateOperation] = needs{match: true} // two types of API Management do
	x.answers(200, `{"size": 1}`).must(nil, small)
	if got := x.headers[0].Get("If-Match"); got != "*" {
		t.Errorf("the create has If-Match %q", got)
	}
}

func TestWhatSomebodyElseChangedIsNotOverwritten(t *testing.T) {
	const at = " /things/a"
	was := object{"thing": "a", "size": 1, "etag": `"7"`}
	for method, next := range map[string]object{"PATCH": {"thing": "a", "size": 2, "etag": "?"}, "DELETE": nil} {
		x := matched(t)
		x.script(map[string][]says{method + at: {{412, nil, `{"error": {"code": "PreconditionFailed"}}`}}})
		if _, refused := x.apply(was, next); !strings.Contains(refused, "changed after ubx had read it, so nothing was done") || !strings.Contains(refused, "PreconditionFailed") {
			t.Errorf("%s says %q", method, refused)
		}

		// Without a read there is no ETag, and nothing is sent.
		x = matched(t)
		x.script(map[string][]says{"GET" + at: {{403, nil, `{}`}}})
		if _, refused := x.apply(object{"thing": "a", "size": 1}, next); !strings.Contains(refused, "Nothing was sent") {
			t.Errorf("%s after a failed read says %q", method, refused)
		}
	}

	x := matched(t)
	x.script(map[string][]says{"GET" + at: {{404, nil, `{}`}}})
	if _, refused := x.apply(object{"thing": "a", "size": 1}, nil); refused != "" {
		t.Errorf("a delete of what is gone says %q", refused)
	}
	if got := fmt.Sprint(x.got); strings.Contains(got, "DELETE") {
		t.Errorf("the API got %s", got)
	}
}
