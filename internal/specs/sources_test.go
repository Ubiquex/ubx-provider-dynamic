package specs

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/ubiquex/ubx-provider-dynamic/internal/published"
)

// Each of ubx's own providers that has no list of things has a source, and what it
// is made from is always the same: a commit, and not a branch, or a file that is here.
func TestSources(t *testing.T) {
	all, err := Sources(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, one := range published.All() {
		of := Of(all, one.Name)
		if listed := one.Name == "azure" || one.Name == "google"; listed != (len(of) == 0) {
			t.Errorf("%s has %d sources", one.Name, len(of))
		}
		for _, s := range of {
			at := s.Fixed(".")
			if _, err := os.Stat(at); err != nil && !regexp.MustCompile(`^https://raw\.githubusercontent\.com/[^/]+/[^/]+/[0-9a-f]{40}/[^{}]+$`).MatchString(at) {
				t.Errorf("%s is made from %s, which can change", s.Member, at)
			}
		}
	}
	if got := Of(all, "datadog"); len(got) != 2 || got["datadog_v2"].Live == got["datadog"].Live {
		t.Errorf("the sources of datadog are %v, and there are two", got)
	}
}

func TestSourcesThatAreWrong(t *testing.T) {
	dir := t.TempDir()
	for _, line := range []string{"aws\thttps://example.com/a.zip", "aws\ta\tb\tc", "aws\ta\tb\tredocly\td"} {
		if err := os.WriteFile(filepath.Join(dir, sourcesFile), []byte(line+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if got, err := Sources(dir); err == nil {
			t.Errorf("%q is read as %v", line, got)
		}
	}
	if err := Newest(".", "nobody"); err == nil || !strings.Contains(err.Error(), "nobody") {
		t.Errorf("a provider that isn't there: %v", err)
	}
}
