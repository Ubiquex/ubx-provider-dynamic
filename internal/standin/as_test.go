package standin

import (
	"encoding/json"
	"testing"
)

// A client reads a thing and sends it back. That changes nothing that is fixed,
// though the API shows more than the create had, and the client sends less.
func TestWhatIsSentAsItIs(t *testing.T) {
	for name, c := range map[string]struct {
		sent, had, seen string
		want            bool
	}{
		"as the create had it":            {`{"a": 1}`, `{"a": 1}`, `{"a": 1, "id": "x"}`, true},
		"as an answer shows it":           {`{"a": 1, "id": "x"}`, `{"a": 1}`, `{"a": 1, "id": "x"}`, true},
		"another value":                   {`{"a": 2}`, `{"a": 1}`, `{"a": 1}`, false},
		"something that nobody had":       {`{"a": 1, "b": 1}`, `{"a": 1}`, `{"a": 1}`, false},
		"a list":                          {`[{"a": 1, "id": "x"}]`, `[{"a": 1}]`, `[{"a": 1, "id": "x"}]`, true},
		"a list with one more":            {`[{"a": 1}, {"a": 1}]`, `[{"a": 1}]`, `[{"a": 1}]`, false},
		"another one in a list":           {`["b"]`, `["a"]`, `["a"]`, false},
		"where there was nothing":         {`{}`, `null`, `null`, false},
		"what the API never showed again": {`"made up"`, `"made up"`, `null`, true},
	} {
		var sent, had, seen any
		for v, text := range map[*any]string{&sent: c.sent, &had: c.had, &seen: c.seen} {
			if err := json.Unmarshal([]byte(text), v); err != nil {
				t.Fatal(err)
			}
		}
		if got := as(sent, had, seen); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

// secrets/s:addVersion is a method of a secret, and no secret of that name.
func TestAVerbBehindAThing(t *testing.T) {
	s := &Spec{}
	for _, path := range []string{"v1/secrets/{secretsId}", "v1/secrets/{secretsId}:addVersion", "v1/secrets/all"} {
		s.routes = append(s.routes, &route{template: path, parts: split(path), raw: map[string]bool{}})
	}
	for path, want := range map[string][2]string{
		"/v1/secrets/a":            {"v1/secrets/{secretsId}", "a"},
		"/v1/secrets/a:addVersion": {"v1/secrets/{secretsId}:addVersion", "a"},
		"/v1/secrets/all":          {"v1/secrets/all", ""},
	} {
		if r, values := s.find(path); r == nil || r.template != want[0] || values["secretsId"] != want[1] {
			t.Errorf("%s is %v with %v, want %v", path, r, values, want)
		}
	}
}
