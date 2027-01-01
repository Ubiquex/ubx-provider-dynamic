// Package owned knows what only a server sets where the spec doesn't mark it.
// Kubernetes has no mark for that at all: its spec says "Populated by the system.
// Read-only." in the text. An attribute like that must be one that nobody can
// set. Otherwise the undo of a change sends back the resourceVersion of before,
// and the API server refuses it.
//
// It goes by the words of a description, and by a list for each provider.
package owned

import (
	"embed"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"

	"github.com/ubiquex/ubx-provider-dynamic/internal/names"
)

// says are the fixed words of a description. They are a sentence, or stand in
// brackets. "In Basic tables: read only property" and "this field is output only
// for pull queues" are about some cases, and there a person can set it in the rest.
var says = []*regexp.Regexp{
	regexp.MustCompile(`(?i)(?:^|[.)\]@;]\s*|\()\[?(?:output[- ]?only|read[- ]only|response only|auto-generated)(?: field)?\s*(?:[.,)\]]|$)`),
	regexp.MustCompile(`(?i)(?:^|[.)]\s+)this (?:is an? |field is |property is )(?:read|output)[- ]only(?: field| property)?\s*(?:[.,]|and |generated |$)`),
}

var hints = []string{"only", "Only", "ONLY", "uto-generated", "UTO-GENERATED"}

// Said is that a description says in fixed words that only the server sets it.
func Said(description string) bool {
	if !slices.ContainsFunc(hints, func(h string) bool { return strings.Contains(description, h) }) {
		return false // most of them, and looking for the whole words takes long
	}
	return slices.ContainsFunc(says, func(r *regexp.Regexp) bool { return r.MatchString(description) })
}

//go:embed lists/*.txt
var files embed.FS

// Line is one of a list: a type and the path of an attribute of it. The type *
// is every one, and a path that begins with **. is at every depth.
//
// Moves is that the server gives it another value without anybody having
// changed anything. Tag is that it says which state of the thing a change is for.
type Line struct {
	Type, Path string
	Moves, Tag bool
}

// Is reports whether the line is about an attribute of a type.
func (l Line) Is(typeName, path string) bool {
	if l.Type != "*" && l.Type != typeName {
		return false
	}
	end, anywhere := strings.CutPrefix(l.Path, "**.")
	return path == end || anywhere && strings.HasSuffix(path, "."+end)
}

var all = sync.OnceValue(func() map[string][]Line {
	out := map[string][]Line{}
	dir, _ := files.ReadDir("lists")
	for _, f := range dir {
		raw, _ := files.ReadFile("lists/" + f.Name())
		provider := strings.TrimSuffix(f.Name(), ".txt")
		for _, line := range strings.Split(string(raw), "\n") {
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			w := strings.Fields(line)
			if len(w) < 2 || len(w) > 3 || len(w) == 3 && w[2] != "moves" && w[2] != "tag" {
				panic(fmt.Sprintf("internal/owned/lists/%s: %q is no type and path", f.Name(), line))
			}
			out[provider] = append(out[provider], Line{w[0], w[1], len(w) == 3 && w[2] == "moves", len(w) == 3 && w[2] == "tag"})
		}
	}
	return out
})

// List has the lines for a provider.
func List(provider string) []Line { return all()[provider] }

// Mark makes what only the server sets computed, and nothing else, in the
// attributes of a type and in the names of it and of its requests. What is in such
// an object is one too, and so is an object that has nothing else in it. except are
// the attributes that the address is made from. They stay, and so does whatever is
// required.
//
// Two attributes can have the same description of what is in them, so the result
// has copies of what is different.
func Mark(typeName string, attrs []*tfprotov6.SchemaAttribute, except []string, trees ...names.Tree) []*tfprotov6.SchemaAttribute {
	provider, _, _ := strings.Cut(typeName, "_")
	m := marker{typeName: typeName, lines: slices.DeleteFunc(slices.Clone(List(provider)), func(l Line) bool { return l.Type != "*" && l.Type != typeName })}
	return m.mark(attrs, except, "", trees)
}

type marker struct {
	typeName string
	lines    []Line
}

func (m marker) mark(attrs []*tfprotov6.SchemaAttribute, except []string, at string, trees []names.Tree) []*tfprotov6.SchemaAttribute {
	out := slices.Clone(attrs)
	for i, a := range attrs {
		path, here := at+a.Name, names.Called(trees, a.Name)
		if slices.Contains(except, path) {
			continue
		}
		var line Line
		if j := slices.IndexFunc(m.lines, func(l Line) bool { return l.Is(m.typeName, path) }); j >= 0 {
			line = m.lines[j]
		}
		for _, n := range here {
			n.Moves, n.Tag = line.Moves, line.Tag && !n.ReadOnly // a request has no place for it then
		}
		if a.Computed && !a.Optional {
			continue
		}
		if !a.Required && (line.Path != "" || Said(a.Description)) {
			out[i] = only(a)
			for _, n := range here {
				own(n)
			}
			continue
		}
		if a.NestedType == nil {
			continue
		}
		in := m.mark(a.NestedType.Attributes, except, path+".", names.Within(here))
		if slices.Equal(in, a.NestedType.Attributes) {
			continue
		}
		one, nested := *a, *a.NestedType
		nested.Attributes, one.NestedType = in, &nested
		out[i] = &one
		if !a.Required && !slices.ContainsFunc(in, func(a *tfprotov6.SchemaAttribute) bool { return a.Optional || a.Required }) {
			out[i] = only(&one)
			for _, n := range here {
				own(n)
			}
		}
	}
	return out
}

// only is an attribute that nobody can set, and nothing in it either.
func only(a *tfprotov6.SchemaAttribute) *tfprotov6.SchemaAttribute {
	one := *a
	one.Required, one.Optional, one.Computed, one.WriteOnly = false, false, true, false
	if a.NestedType != nil {
		nested := *a.NestedType
		nested.Attributes = make([]*tfprotov6.SchemaAttribute, len(a.NestedType.Attributes))
		for i, in := range a.NestedType.Attributes {
			nested.Attributes[i] = only(in)
		}
		one.NestedType = &nested
	}
	return &one
}

func own(n *names.Name) {
	n.ReadOnly, n.CreateOnly, n.WriteOnly, n.Masked = true, false, false, false
	for _, in := range n.Children {
		own(in)
	}
}
