package typename

import (
	"embed"
	"fmt"
	"slices"
	"strings"
	"sync"
)

// A name is in every ledger that has a thing of the type. So a name that was
// given once stays: names/<provider>.txt has every type with its address, and
// what is there counts, whatever the rule in address.go would say today.
//
//go:embed names
var files embed.FS

// Fixed has the names of one provider that are given.
type Fixed struct {
	Lines  []Line
	byName map[string]string // name -> address
	byAddr map[string]string // address -> name
	same   map[string]string // address -> the name that another address has
}

// Line is one line of a file: a name, its address, and why the name isn't the
// one that the rule gives, if it isn't. Reasons has what can stand there.
type Line struct{ Name, Address, Why string }

// Reasons are why a name isn't the shortest one of the rule.
var Reasons = map[string]string{
	"place":   "the same thing is in two places, and the name says which",
	"version": "the older way to the same thing, and the name says so",
	"known":   "people know it by this name",
	"trap":    "the short name means something else to people who know another provider",
	"clear":   "the words of the address don't say what it is",
	Same:      "another address of the type that has this name. It isn't used",
	Gone:      "the specs that are used don't have it any more. Ledgers have the name, so nothing else gets it",
}

// Gone is the reason for a type that isn't offered any more.
const Gone = "gone"

// Same is the reason for an address that has the name of another one.
const Same = "same"

var given sync.Map // family -> func() *Fixed

// FixedNames are the given names of a provider. One that has no file has none.
func FixedNames(provider string) *Fixed {
	read, _ := given.LoadOrStore(Family(provider), sync.OnceValue(func() *Fixed {
		text, _ := files.ReadFile("names/" + Family(provider) + ".txt")
		f, err := ParseFixed(string(text))
		if err != nil {
			panic(fmt.Sprintf("names/%s.txt: %v", Family(provider), err)) // a test reads every file
		}
		return f
	}))
	return read.(func() *Fixed)()
}

// ParseFixed reads the text of a file of names. A name or an address that is
// there twice is an error.
func ParseFixed(text string) (*Fixed, error) {
	f := &Fixed{byName: map[string]string{}, byAddr: map[string]string{}, same: map[string]string{}}
	for line := range strings.Lines(text) {
		line = strings.TrimSuffix(line, "\n")
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.Split(line, "\t")
		if len(parts) < 2 || len(parts) > 3 {
			return nil, fmt.Errorf("%q isn't a name, an address and a reason", line)
		}
		l := Line{Name: parts[0], Address: parts[1]}
		if len(parts) == 3 {
			l.Why = parts[2]
		}
		f.Lines = append(f.Lines, l)
		if l.Why == Same {
			f.same[key(l.Address)] = l.Name
			continue
		}
		if at, twice := f.byName[l.Name]; twice {
			return nil, fmt.Errorf("%s is the name of %s and of %s", l.Name, at, l.Address)
		}
		if name, twice := f.byAddr[key(l.Address)]; twice {
			return nil, fmt.Errorf("%s has two names, %s and %s", l.Address, name, l.Name)
		}
		f.byName[l.Name], f.byAddr[key(l.Address)] = l.Address, l.Name
	}
	for address, name := range f.same {
		if f.byName[name] == "" || f.byAddr[address] != "" {
			return nil, fmt.Errorf("%s is to be the same as %s, which has no address of its own", address, name)
		}
	}
	return f, nil
}

// key is an address to look up. Azure doesn't care about capitals, and its specs
// have resourceGroups and resourcegroups.
func key(address string) string { return strings.ToLower(address) }

// At is the given name of an address, or "".
func (f *Fixed) At(address string) string { return f.byAddr[key(address)] }

// Of is the address that a given name belongs to, or "".
func (f *Fixed) Of(name string) string { return f.byName[name] }

// Same is the name of the type that an address is a second one of, or "".
func (f *Fixed) Same(address string) string { return f.same[key(address)] }

// Choose is the name for an address: the given one, or the first of names that
// nothing else has. taken has the names of this document so far, each with its
// address, and Choose adds the one it finds.
func (f *Fixed) Choose(address string, names []string, taken map[string]string) (string, error) {
	if name := f.At(address); name != "" {
		if at, twice := taken[name]; twice && key(at) != key(address) {
			return "", fmt.Errorf("%s is the name of %s and of %s", name, at, address)
		}
		taken[name] = address
		return name, nil
	}
	i := slices.IndexFunc(names, func(n string) bool { return f.byName[n] == "" && taken[n] == "" })
	if i < 0 {
		return "", fmt.Errorf("every name for %s belongs to something else: %s. Give it a name in internal/typename/names", address, strings.Join(names, ", "))
	}
	taken[names[i]] = address
	return names[i], nil
}
