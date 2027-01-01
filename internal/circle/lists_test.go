package circle

import (
	"slices"
	"strings"
	"testing"

	"github.com/ubiquex/ubx-provider-dynamic/internal/owned"
	"github.com/ubiquex/ubx-provider-dynamic/internal/sensitive"
)

// checkLists looks at the lines of the two lists of a provider. Each is about
// something that is there, and the schema is what the line says. One that was written
// with a wrong name would protect nothing, and nobody would see it.
func checkLists(t *testing.T, s *Snapshot) {
	t.Helper()
	type line struct {
		text string
		is   func(typeName string, path []string, a attribute) (about, done bool)
	}
	var lines []line
	for _, l := range owned.List(s.name) {
		lines = append(lines, line{"what only the server sets: " + l.Type + " " + l.Path, func(typeName string, path []string, a attribute) (bool, bool) {
			return l.Is(typeName, strings.Join(path, ".")), !a.required && !a.optional
		}})
	}
	for _, l := range sensitive.List(s.name) {
		lines = append(lines, line{"secrets: " + l.Type + " " + l.Path, func(typeName string, path []string, a attribute) (bool, bool) {
			return l.Is(typeName, path...), l.Secret == holdsSecret(a)
		}})
	}
	about, done := make([]bool, len(lines)), make([]bool, len(lines))
	var walk func(typeName string, attrs []attribute, at []string)
	walk = func(typeName string, attrs []attribute, at []string) {
		for _, a := range attrs {
			path := append(slices.Clip(at), a.name)
			for i, l := range lines {
				if !done[i] {
					is, ok := l.is(typeName, path, a)
					about[i], done[i] = about[i] || is, is && ok
				}
			}
			walk(typeName, a.in, path)
		}
	}
	for name, is := range s.p.schemas {
		walk(name, is.attributes, nil)
	}
	for i, l := range lines {
		if !about[i] {
			t.Errorf("%s: there is no such attribute", l.text)
		} else if !done[i] {
			t.Errorf("%s: the schema doesn't say so", l.text)
		}
	}
}

func holdsSecret(a attribute) bool { return a.sensitive || slices.ContainsFunc(a.in, holdsSecret) }
