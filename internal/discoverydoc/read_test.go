package discoverydoc

import (
	"encoding/json"
	"flag"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ubiquex/ubx-provider-dynamic/internal/published"
)

var update = flag.Bool("update", false, "write testdata/read.txt again")

// onlyThese and notThese are what somebody read in the descriptions of methods.
// testdata/read.txt has the descriptions, so a snapshot with another text shows
// up here. Then look at the diff, correct the tables, and run this with -update.
func TestWhatWasReadIsStillThere(t *testing.T) {
	files, err := filepath.Glob(filepath.Join(published.Dir(t, "google"), "members", "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	said := map[string]map[string]bool{}
	for id := range maps.Keys(onlyThese) {
		said[id] = map[string]bool{}
	}
	for id := range maps.Keys(notThese) {
		said[id] = map[string]bool{}
	}
	for _, file := range files {
		if strings.HasSuffix(file, "_ds.json") {
			continue
		}
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		var member struct {
			RawSpec Document `json:"raw_spec"`
		}
		if err := json.Unmarshal(raw, &member); err != nil {
			t.Fatalf("%s: %v", file, err)
		}
		var walk func(map[string]*rawResource)
		walk = func(rs map[string]*rawResource) {
			for _, r := range rs {
				for _, m := range r.Methods {
					if said[m.ID] != nil {
						said[m.ID][strings.Join(strings.Fields(m.Description), " ")] = true
					}
				}
				walk(r.Resources)
			}
		}
		walk(member.RawSpec.Resources)
	}
	var out strings.Builder
	for _, id := range slices.Sorted(maps.Keys(said)) {
		if len(said[id]) == 0 {
			fmt.Fprintf(&out, "%s\n\tisn't in the snapshot\n", id)
		}
		for _, text := range slices.Sorted(maps.Keys(said[id])) {
			fmt.Fprintf(&out, "%s\n\t%s\n", id, text)
		}
	}
	const at = "testdata/read.txt"
	if *update {
		if err := os.WriteFile(at, []byte(out.String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(at)
	if err != nil {
		t.Fatal(err)
	}
	if string(want) != out.String() {
		t.Errorf("a description isn't what was read any more. Run this with -update, look at the diff of %s, and correct onlyThese and notThese", at)
	}
}
