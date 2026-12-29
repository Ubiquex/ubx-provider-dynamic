// Package published gives tests the snapshots that ubx's own providers are
// published with, github.com/Ubiquex/ubx-schema-<name>, at the versions in
// snapshots.txt.
//
// They are 600 MB, so they aren't in this repository, and a test doesn't fetch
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
type Snapshot struct {
	Name, Version, Commit string
}

// All are the snapshots of snapshots.txt.
func All() []Snapshot {
	var out []Snapshot
	for line := range strings.Lines(list) {
		f := strings.Fields(line)
		out = append(out, Snapshot{f[0], f[1], f[2]})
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
		return dir
	}
	t.Fatalf("snapshots.txt has no %s", name)
	return ""
}
