package circle

import (
	"slices"
	"testing"
)

// checkTwice looks for an object with two attributes of one name, in every type and
// at every depth. Such a schema is an error, and which of the two counts is chance.
func checkTwice(t *testing.T, s *Snapshot) {
	t.Helper()
	for name, is := range s.p.schemas {
		for _, at := range doubled(is.attributes, name) {
			t.Errorf("%s is there twice", at)
		}
	}
}

func doubled(attrs []attribute, at string) (out []string) {
	had := map[string]bool{}
	for _, a := range attrs {
		if had[a.name] {
			out = append(out, at+"."+a.name)
		}
		had[a.name] = true
		out = append(out, doubled(a.in, at+"."+a.name)...)
	}
	return out
}

func TestDoubled(t *testing.T) {
	got := doubled([]attribute{{name: "a", in: []attribute{{name: "x"}, {name: "y", in: []attribute{{name: "z"}, {name: "z"}}}, {name: "x"}}}, {name: "x"}, {name: "a"}}, "thing")
	if want := []string{"thing.a.y.z", "thing.a.x", "thing.a"}; !slices.Equal(got, want) {
		t.Errorf("got %v", got)
	}
}
