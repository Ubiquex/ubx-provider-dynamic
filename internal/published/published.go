// Package published gives tests the snapshots of ubx's own providers: the published
// ones, github.com/Ubiquex/ubx-schema-<name> at the versions in snapshots.txt, and
// what this repository makes after them.
//
// They are 900 MB, so they aren't in this repository, and a test doesn't fetch
// them. scripts/fetch-schemas.sh does, and UBX_SCHEMAS says where it put them.
package published

import (
	_ "embed"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

//go:embed snapshots.txt
var list string

// Snapshot is one line of snapshots.txt.
//
// The tests use the one that is made from the sources in internal/specs, and Made is
// its Digest. The published one at Version is what it is made after. When the new one
// is published it has the same digest, and then Version and Commit are the new ones.
type Snapshot struct {
	Name, Version, Commit, Made string
}

// String is how the files with results call it.
func (s Snapshot) String() string {
	return s.Name + " after " + s.Version
}

// All are the snapshots of snapshots.txt.
func All() []Snapshot {
	var out []Snapshot
	for line := range strings.Lines(list) {
		f := strings.Fields(line)
		out = append(out, Snapshot{f[0], f[1], f[2], f[3]})
	}
	return out
}

// Dir is where the snapshot of a provider is. Without UBX_SCHEMAS the test is
// skipped, but not in CI: there it fails, because a skipped test looks like one
// that passed.
func Dir(t testing.TB, name string) string {
	t.Helper()
	root := os.Getenv("UBX_SCHEMAS")
	switch {
	case root == "" && os.Getenv("CI") != "":
		t.Fatal("UBX_SCHEMAS isn't set. In CI this test has to run: call scripts/fetch-schemas.sh first")
	case root == "":
		t.Skip("needs the published snapshots: scripts/fetch-schemas.sh <dir>, then set UBX_SCHEMAS=<dir>")
	}
	for _, s := range All() {
		if s.Name != name {
			continue
		}
		dir := filepath.Join(root, name)
		head, err := exec.Command("git", "-C", dir, "rev-parse", "HEAD").Output()
		if err != nil {
			t.Fatalf("no snapshot of %s in %s: call scripts/fetch-schemas.sh again (%v)", name, dir, err)
		}
		if got := strings.TrimSpace(string(head)); got != s.Commit {
			t.Fatalf("%s is at %s, and snapshots.txt has %s, %s: call scripts/fetch-schemas.sh again", dir, got, s.Version, s.Commit)
		}
		made := dir + "-made"
		if got, err := Digest(made); err != nil || got != s.Made {
			t.Fatalf("%s has the digest %q, and snapshots.txt has %q (%v): remove it and call scripts/fetch-schemas.sh again. If a source or the code that makes it has changed, write the new digest down", made, got, s.Made, err)
		}
		return made
	}
	t.Fatalf("snapshots.txt has no %s", name)
	return ""
}
