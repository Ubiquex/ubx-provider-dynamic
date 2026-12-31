package specs

import (
	"bytes"
	"cmp"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// List is which specs a provider is made from.
type List struct {
	Commit string
	Things int // how many there are, with the ones that aren't used. For Google it is how many documents
	Specs  []Spec
}

// Spec is one of them. Name is the name of its member in the snapshot.
type Spec struct {
	Name, Path string
	Things     []Thing
}

// Thing is an address that can be read and deleted. The provider decides whether
// there is a type for it. Required is what a create has to have, and Older is
// that a newer version of the service is there and doesn't repeat this spec.
type Thing struct {
	Address  string
	Methods  []string
	Required []string
	Older    bool
}

// Left is a thing that isn't used, with the newest spec that has it.
type Left struct{ Address, Reason, Path string }

// Why a thing isn't used. The ones below come from the specs, and the others are
// decided by a person, in a file of rules.
const (
	Preview = "preview"
	Dropped = "dropped"
	Renamed = "renamed"
	Fixed   = "fixed"

	// These are for a whole document of Google.
	Nothing   = "nothing"
	OtherOne  = "other-version"
	OnlyThere = "only-there"
	New       = "new"
)

// Published is in the place of a path for a document that the repository doesn't
// have. The one in the snapshot of before is used again.
const Published = "published"

// Reasons are what a line of the file with the rest can say.
var Reasons = map[string]string{
	Preview:       "only a preview version has it",
	Dropped:       "a newer version of the same file doesn't have it any more",
	Renamed:       "a newer version has the same thing, and only the last word of its address is another",
	Fixed:         "the newest version can't read and delete it any more",
	"shut-down":   "the service or the thing is shut down",
	"replaced":    "the service has a newer way to the same thing, and that one is used",
	"stack-admin": "it is for the people who run Azure Stack, and not in Azure",
	"sample":      "an example that Microsoft writes for authors of specs",
	"other-cloud": "a mirror of a thing in another cloud, which has a provider of its own",
	"publisher":   "it is for the people who build a service of Azure, and not for the ones who use it",

	Nothing:     "there is nothing in it that can be made, read and deleted",
	OtherOne:    "another version of the API is used, and has all that this one has",
	OnlyThere:   "another version of the API is used, and lacks something that this one has",
	New:         "nobody has looked at it yet",
	"ads":       "it is for advertising, and for measuring what people do",
	"workspace": "it is what people and companies have in Google Workspace",
	"shop":      "it is for what is sold or published: apps, games, videos, goods, and places on a map",
	"data":      "it holds the data of an application, and not what an application runs on",
}

// Keep is the reason of a rule that uses a thing which is dropped or renamed.
const Keep = "keep"

// Rule is for whatever is below a folder of the repository, or at an address
// that begins with At behind its last /providers/. A * in it is one word.
type Rule struct{ At, Reason, Words string }

// ParseRules reads a file of rules: where, the reason, and in words why.
func ParseRules(text string) ([]Rule, error) {
	var out []Rule
	for line := range strings.Lines(text) {
		line = strings.TrimSuffix(line, "\n")
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.Split(line, "\t")
		if len(f) != 3 || f[2] == "" {
			return nil, fmt.Errorf("%q isn't a place, a reason and why", line)
		}
		if _, ok := Reasons[f[1]]; !ok && f[1] != Keep {
			return nil, fmt.Errorf("%q isn't one of the Reasons in list.go", f[1])
		}
		out = append(out, Rule{f[0], f[1], f[2]})
	}
	return out, nil
}

// match is the rule that leaves an address out, or nil.
func match(rules []Rule, path, address string) *Rule {
	for i, r := range rules {
		in := address
		if strings.HasPrefix(r.At, "specification/") {
			in = path
		} else if at := strings.LastIndex(address, "/providers/"); at >= 0 {
			in = address[at+len("/providers/"):]
		}
		if begins(strings.ToLower(in), strings.ToLower(r.At)) {
			return &rules[i]
		}
	}
	return nil
}

func begins(s, with string) bool {
	have, want := strings.Split(s, "/"), strings.Split(with, "/")
	if len(have) < len(want) {
		return false
	}
	for i, w := range want {
		if w != "*" && w != have[i] {
			return false
		}
	}
	return true
}

// Text is the list as a file. A person reads it, and the diff of a new run says
// what that changes: a type that goes away or is new, and what has become
// required.
func (l *List) Text(provider string, left []Left) []byte {
	var out bytes.Buffer
	used, are := 0, "things can be read and deleted"
	for _, s := range l.Specs {
		used += len(s.Things)
	}
	if provider == "google" { // a rule there is for a whole document
		used, are = l.Things-len(left), "documents are in the repository"
	}
	by := map[string]int{}
	for _, one := range left {
		by[one.Reason]++
	}
	fmt.Fprintf(&out, "# The specs that the provider %s is made from. go run ./cmd/spec-list %s writes this file.\n", provider, provider)
	fmt.Fprintf(&out, "# %d %s. %d are here, and %d are in %s-left-out.txt:\n", l.Things, are, used, len(left), provider)
	for _, reason := range slices.Sorted(maps.Keys(by)) {
		fmt.Fprintf(&out, "#   %d %s: %s\n", by[reason], reason, Reasons[reason])
	}
	out.WriteString("# A line with a name is a spec, and the ones under it are its things: the address, the methods, and what a create has\n# to have.")
	if provider == "google" {
		out.WriteString(" \"" + Published + "\" is a document that the repository doesn't have. The one in the last snapshot is used again.\n")
	} else {
		out.WriteString(" \"older\" is that the service has a newer version without this spec. Somebody has to look whether it is still right.\n")
	}
	fmt.Fprintf(&out, "commit\t%s\n", l.Commit)
	for _, s := range l.Specs {
		fmt.Fprintf(&out, "%s\t%s\n", s.Name, s.Path)
		for _, t := range s.Things {
			line := "\t" + t.Address + "\t" + strings.Join(t.Methods, " ") + "\t" + strings.Join(t.Required, " ")
			if t.Older {
				line += "\tolder"
			}
			out.WriteString(strings.TrimRight(line, "\t") + "\n")
		}
	}
	return out.Bytes()
}

// LeftText is the file with what isn't used.
func LeftText(provider string, left []Left) []byte {
	var out bytes.Buffer
	what := "The things that the provider %s doesn't have: the address, why, and the newest spec with it."
	if provider == "google" {
		what = "The documents that the provider %s isn't made from: the API and its version, why, and how many things it can make, read and delete."
	}
	fmt.Fprintf(&out, "# "+what+"\n# go run ./cmd/spec-list %s writes this file. What a person has decided is in %s-rules.txt.\n", provider, provider, provider)
	for _, l := range left {
		fmt.Fprintf(&out, "%s\t%s\t%s\n", l.Address, l.Reason, l.Path)
	}
	return out.Bytes()
}

// Load reads the list of a provider and what it leaves out.
func Load(dir, provider string) (*List, []Left, error) {
	text, err := os.ReadFile(filepath.Join(dir, provider+".txt"))
	if err != nil {
		return nil, nil, err
	}
	list, err := Parse(string(text))
	if err != nil {
		return nil, nil, err
	}
	if text, err = os.ReadFile(filepath.Join(dir, provider+"-left-out.txt")); err != nil {
		return nil, nil, err
	}
	left, err := ParseLeft(string(text))
	return list, left, err
}

// Parse reads a list.
func Parse(text string) (*List, error) {
	l := &List{}
	for line := range strings.Lines(text) {
		line = strings.TrimSuffix(line, "\n")
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.Split(line, "\t")
		switch {
		case len(f) == 2 && f[0] == "commit":
			l.Commit = f[1]
		case len(f) == 2 && f[0] != "":
			l.Specs = append(l.Specs, Spec{Name: f[0], Path: f[1]})
		case len(f) >= 3 && f[0] == "" && len(l.Specs) > 0:
			f = append(f, "", "")
			s := &l.Specs[len(l.Specs)-1]
			s.Things = append(s.Things, Thing{Address: f[1], Methods: strings.Fields(f[2]), Required: strings.Fields(f[3]), Older: f[4] == "older"})
		default:
			return nil, fmt.Errorf("%q isn't a line of a list", line)
		}
	}
	return l, nil
}

// ParseLeft reads the file with what isn't used.
func ParseLeft(text string) ([]Left, error) {
	var out []Left
	for line := range strings.Lines(text) {
		line = strings.TrimSuffix(line, "\n")
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.Split(line, "\t")
		if len(f) != 3 {
			return nil, fmt.Errorf("%q isn't an address, a reason and a spec", line)
		}
		out = append(out, Left{f[0], f[1], f[2]})
	}
	return out, nil
}

// Changes says what is another between two lists, for the person who has to
// decide about it: what goes away and what has become required first.
func Changes(before, after *List, left []Left) []string {
	type at struct {
		Thing
		spec string
	}
	things := func(l *List) map[string]at {
		out := map[string]at{}
		for _, s := range l.Specs {
			for _, t := range s.Things {
				out[strings.ToLower(t.Address)] = at{t, s.Path}
			}
		}
		return out
	}
	why := map[string]string{}
	for _, l := range left {
		why[strings.ToLower(l.Address)] = Reasons[l.Reason]
	}
	had, has := things(before), things(after)
	var bad, good []string
	for _, a := range slices.Sorted(maps.Keys(had)) {
		now, ok := has[a]
		if !ok {
			bad = append(bad, fmt.Sprintf("GONE      %s: %s. It was in %s", had[a].Address, cmp.Or(why[a], "no spec has it any more"), had[a].spec))
			continue
		}
		for _, name := range now.Required {
			if !slices.Contains(had[a].Required, name) {
				bad = append(bad, fmt.Sprintf("REQUIRED  %s needs %s now, in %s", now.Address, name, now.spec))
			}
		}
		for _, m := range had[a].Methods {
			if !slices.Contains(now.Methods, m) {
				bad = append(bad, fmt.Sprintf("METHOD    %s has no %s any more, in %s", now.Address, m, now.spec))
			}
		}
		for _, name := range had[a].Required {
			if !slices.Contains(now.Required, name) {
				good = append(good, fmt.Sprintf("optional  %s doesn't need %s any more", now.Address, name))
			}
		}
	}
	for _, a := range slices.Sorted(maps.Keys(has)) {
		if _, ok := had[a]; !ok {
			good = append(good, "new       "+has[a].Address)
		}
	}
	return append(bad, good...)
}
