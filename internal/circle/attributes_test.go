package circle

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// checkTally compares how many properties have an attribute with
// testdata/<provider>-attributes.txt, or writes it.
func checkTally(t *testing.T, s *Snapshot) Tally {
	t.Helper()
	got, err := s.Tally()
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join("testdata", s.name+"-attributes.txt")
	if *update {
		if err := os.WriteFile(file, got.file(s.name), 0o644); err != nil {
			t.Fatal(err)
		}
		return got
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var had []string
	for line := range strings.Lines(string(raw)) {
		if !strings.HasPrefix(line, "#") {
			had = append(had, strings.TrimSuffix(line, "\n"))
		}
	}
	is := got.lines()
	for _, line := range is {
		if !slices.Contains(had, line) {
			t.Errorf("%s: now it is %q. If that is right, call the test with -update", file, line)
		}
	}
	for _, line := range had {
		if !slices.Contains(is, line) {
			t.Errorf("%s: it was %q", file, line)
		}
	}
	return got
}
