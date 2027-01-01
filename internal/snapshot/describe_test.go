package snapshot

import (
	"flag"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"

	"github.com/ubiquex/ubx-provider-dynamic/internal/about"
	"github.com/ubiquex/ubx-provider-dynamic/internal/published"
)

var update = flag.Bool("update", false, "write testdata/no-words again")

// noSentence is what may not be in a description: HTML, Markdown, an address and a dash
// that people take for a machine's.
var noSentence = regexp.MustCompile("</?(?:a|b|br|code|div|em|i|li|ol|p|pre|span|strong|table|td|tr|ul|h[1-6])[ >/]|&[a-z]+;|\\]\\(|\\*\\*|`|https?://|[\u2014\u2013]|[\n\t]|  ")

// TestEveryTypeSaysWhatItIs looks at the description of every type of all eight.
//
// testdata/no-words/<provider>.txt has the types whose spec says nothing that the
// name doesn't, so that a new one is seen: maybe it needs a sentence in
// internal/about/words.
//
//	UBX_SCHEMAS=<dir> go test ./internal/snapshot -run SaysWhatItIs -update
func TestEveryTypeSaysWhatItIs(t *testing.T) {
	type one struct {
		schema *tfprotov6.Schema
		by     string
	}
	had := map[string]bool{}
	t.Run("types", func(t *testing.T) {
		got := make(chan []string, len(published.All()))
		for _, p := range published.All() {
			t.Run(p.Name, func(t *testing.T) {
				snap, err := LoadSplit(published.Dir(t, p.Name))
				if err != nil {
					t.Fatal(err)
				}
				types := map[string]one{}
				if p.Name == "aws" {
					built, err := MergeCloudFormationGroup(snap)
					if err != nil {
						t.Fatal(err)
					}
					for name, r := range built {
						types[name] = one{r.Schema, r.SaidBy}
					}
				} else {
					built, _, err := MergeOpenAPIGroup(snap)
					if err != nil {
						t.Fatal(err)
					}
					for name, r := range built {
						types[name] = one{r.Schema, r.SaidBy}
					}
				}
				got <- slices.Collect(maps.Keys(types))
				var silent []string
				count := map[string]int{}
				for _, name := range slices.Sorted(maps.Keys(types)) {
					is := types[name]
					count[is.by]++
					if is.by == about.FromName {
						silent = append(silent, name)
					}
					if wrong := wrongIn(is.schema.Block.Description); wrong != "" {
						t.Errorf("%s: %s: %q", name, wrong, is.schema.Block.Description)
					}
				}
				t.Logf("%d types, described by %v", len(types), count)
				compareNames(t, filepath.Join("testdata", "no-words", p.Name+".txt"), silent)
			})
		}
		close(got)
		for names := range got {
			for _, name := range names {
				had[name] = true
			}
		}
	})
	if len(had) == 0 || t.Failed() {
		return // skipped, or one provider alone
	}
	for _, name := range about.Known() {
		if provider, _, _ := strings.Cut(name, "_"); !had[name] && hasAny(had, provider+"_") {
			t.Errorf("internal/about/words has %s, and there is no such type", name)
		}
	}
}

func hasAny(all map[string]bool, prefix string) bool {
	for name := range all {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}

func wrongIn(text string) string {
	switch {
	case text == "":
		return "has no description"
	case len(strings.Fields(text)) < 3:
		return "says too little"
	case !strings.ContainsRune(`.!?)"`, rune(text[len(text)-1])):
		return "doesn't end"
	case text[0] >= 'a' && text[0] <= 'z':
		return "begins in the middle"
	}
	if at := noSentence.FindString(text); at != "" {
		return fmt.Sprintf("has %q in it", at)
	}
	return ""
}

func TestWrongIn(t *testing.T) {
	for text, want := range map[string]string{
		"": "has no description", "A sink.": "says too little", "A sink of a pipeline": "doesn't end", "of a pipeline here.": "begins in the middle",
		"A <b>sink</b> of it.": `has "<b>" in it`, "A sink, see https://example.com/a.": `has "https://" in it`, "A sink of a pipeline.": "",
	} {
		if got := wrongIn(text); got != want {
			t.Errorf("%q: got %q, want %q", text, got, want)
		}
	}
}

func compareNames(t *testing.T, file string, got []string) {
	t.Helper()
	text := strings.Join(got, "\n") + "\n"
	if *update {
		if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	before := strings.Fields(string(want))
	for _, name := range got {
		if !slices.Contains(before, name) {
			t.Errorf("the spec says nothing about %s. Write a sentence into internal/about/words if people look for it, and then call the test with -update", name)
		}
	}
	for _, name := range before {
		if !slices.Contains(got, name) {
			t.Errorf("%s isn't there any more, or is described now: call the test with -update", name)
		}
	}
}
