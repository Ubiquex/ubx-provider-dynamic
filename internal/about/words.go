package about

import (
	"embed"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// words/<provider>.txt has a type in each line, the other words that people use
// for it, and a sentence if the spec has none that says what it is. What begins with
// "to " is what people want to do with it.
// words/services.txt has what people call a service whose name in the spec is an
// abbreviation or an older one.
//
//go:embed words/*.txt
var files embed.FS

type other struct {
	words    []string
	sentence string
}

var (
	others   = map[string]other{}
	services = map[string]string{}
)

func init() {
	dir, err := files.ReadDir("words")
	if err != nil {
		panic(err)
	}
	for _, f := range dir {
		text, _ := files.ReadFile("words/" + f.Name())
		for line := range strings.Lines(string(text)) {
			line = strings.TrimSuffix(line, "\n")
			if line == "" || line[0] == '#' {
				continue
			}
			name, rest, _ := strings.Cut(line, "\t")
			if f.Name() == "services.txt" {
				services[name] = rest
				continue
			}
			words, sentence, _ := strings.Cut(rest, "\t")
			o := other{sentence: sentence}
			if words != "" {
				o.words = strings.Split(words, ", ")
			}
			if _, twice := others[name]; twice || words+sentence == "" {
				panic(fmt.Sprintf("words/%s: %s is there twice, or has nothing", f.Name(), name)) // a test reads every file
			}
			others[name] = o
		}
	}
}

// Known are the types that the files have words or a sentence for. A test looks
// whether they are still there.
func Known() []string {
	return slices.Sorted(maps.Keys(others))
}
