// Package sensitive decides which attributes are secrets. ubx takes only the name of a
// declared secret for one, and shows a fingerprint in the place of its value. For
// everything else the value is in the plan, on the page for the approval and in the
// ledger, which can't be changed afterwards.
//
// Three things say it. The spec does, with x-ms-secret, x-sensitive or the format
// "password" (schema.Secret). The lists here say it for what the specs leave out. And
// the name of an attribute can sound like a secret (schema.SoundsSecret). Such a name
// has to be on a list, as a secret or as none. Until somebody has decided it counts as
// one, and the generation of a snapshot fails.
//
// That something is write-only says nothing. At AWS the bucket that the code of a
// function came from is write-only too. Together with such a name it is a secret, and
// that follows from the name.
package sensitive

import (
	"embed"
	"fmt"
	"path"
	"slices"
	"strings"
	"sync"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/ubiquex/ubx-provider-dynamic/internal/names"
	uschema "github.com/ubiquex/ubx-provider-dynamic/internal/schema"
)

// Each line of a list is "secret" or "none", a type, and the path of an attribute of
// it. A * stands for any part of a name, so the type * is every one. A
// path that begins with **. is at every depth. all.txt is for every provider, and what
// the list of a provider says comes before it. A line for one type comes before one for
// every type, and then the first one counts.
//
// What a spec marks is a secret, and no line takes that away but one. That is a "none" for
// one type and one path, without a *, and with the reason after a # at its end. It is for a
// mark that is wrong: one on an ID keeps everybody from referring to it.
//
// An object that has names for what is in it is a secret, with everything in it, only
// if a line for its type says so. In the credentials of a service there is a user too.
//
//go:embed lists/*.txt
var files embed.FS

// Line is one of a list.
type Line struct {
	Secret     bool
	Type, Path string
	// Why is the reason of a line that wins over the mark of a spec.
	Why string
}

// Is reports whether the line is about an attribute of a type.
func (l Line) Is(typeName string, parts ...string) bool {
	if !fits(l.Type, typeName) {
		return false
	}
	end, anywhere := strings.CutPrefix(l.Path, "**.")
	want := strings.Split(end, ".")
	if len(want) > len(parts) || !anywhere && len(want) != len(parts) {
		return false
	}
	for i, name := range parts[len(parts)-len(want):] {
		if !fits(want[i], name) {
			return false
		}
	}
	return true
}

// fits is path.Match. That takes long, and hardly a name begins and ends like a pattern.
func fits(pattern, name string) bool {
	const wild = "*?[]\\"
	i := strings.IndexAny(pattern, wild)
	if i < 0 {
		return pattern == name
	}
	if !strings.HasPrefix(name, pattern[:i]) || !strings.HasSuffix(name, pattern[strings.LastIndexAny(pattern, wild)+1:]) {
		return false
	}
	ok, _ := path.Match(pattern, name)
	return ok
}

var all = sync.OnceValue(func() map[string][]Line {
	out := map[string][]Line{}
	dir, _ := files.ReadDir("lists")
	for _, f := range dir {
		raw, _ := files.ReadFile("lists/" + f.Name())
		provider := strings.TrimSuffix(f.Name(), ".txt")
		for line := range strings.Lines(string(raw)) {
			if line = strings.TrimSpace(line); line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			l, err := read(line)
			if err != nil {
				panic(fmt.Sprintf("internal/sensitive/lists/%s: %v", f.Name(), err))
			}
			out[provider] = append(out[provider], l)
		}
		// A line for one type comes first.
		slices.SortStableFunc(out[provider], func(a, b Line) int { return btoi(a.Type == "*") - btoi(b.Type == "*") })
	}
	return out
})

// read is one line of a list.
func read(line string) (Line, error) {
	said, why, reason := strings.Cut(line, " # ")
	w := strings.Fields(said)
	if len(w) != 3 || w[0] != "secret" && w[0] != "none" {
		return Line{}, fmt.Errorf("%q isn't a verdict, a type and a path", line)
	}
	l := Line{Secret: w[0] == "secret", Type: w[1], Path: w[2], Why: strings.TrimSpace(why)}
	if reason && (l.Secret || l.Why == "" || strings.ContainsAny(said, "*?[")) {
		return Line{}, fmt.Errorf("%q has a # at its end, and that is only for a none with one type, one path and a reason", line)
	}
	return l, nil
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// about has the lines for a provider whose path ends with a name, in order. There are
// a lot of attributes, and few names.
func about(provider, name string) []Line {
	key := [2]string{provider, name}
	if had, ok := byName.Load(key); ok {
		return had.([]Line)
	}
	var out []Line
	for _, l := range slices.Concat(List(provider), List("all")) {
		if fits(l.Path[strings.LastIndex(l.Path, ".")+1:], name) {
			out = append(out, l)
		}
	}
	byName.Store(key, out)
	return out
}

var byName sync.Map

// List has the lines of a provider, or those for all of them.
func List(provider string) []Line { return all()[provider] }

// Mark says of the attributes of a type which are secrets, at every depth. undecided
// has the paths of those that sound like one and are on no list. They are marked.
//
// The flag of an attribute is about everything in it. Nothing can be said of what is in
// a value that the schema leaves open, so there the value is one as a whole.
//
// Two attributes can have the same description of what is in them, so the result has
// copies of what is different.
func Mark(typeName string, attrs []*tfprotov6.SchemaAttribute, trees ...names.Tree) (marked []*tfprotov6.SchemaAttribute, undecided []string) {
	provider, _, _ := strings.Cut(typeName, "_")
	m := &marker{typeName: typeName, provider: provider}
	marked = m.mark(attrs, nil, trees, false)
	return marked, m.undecided
}

// Undecided is the error for what sounds like a secret and is on no list, by type. It
// is nil if there is nothing.
func Undecided(all map[string][]string) error {
	var lines []string
	for typeName, paths := range all {
		for _, p := range paths {
			lines = append(lines, "  "+typeName+"\t"+p)
		}
	}
	if len(lines) == 0 {
		return nil
	}
	slices.Sort(lines)
	return fmt.Errorf("these sound like a secret, and nobody has decided whether they are one. Put each into a list in internal/sensitive/lists, as secret or as none:\n%s", strings.Join(slices.Compact(lines), "\n"))
}

type marker struct {
	typeName  string
	provider  string
	undecided []string
}

// listed is what the lists say, and whether they say anything.
func (m *marker) listed(path []string) (secret, decided bool) {
	for _, l := range about(m.provider, path[len(path)-1]) {
		if l.Is(m.typeName, path...) {
			return l.Secret, true
		}
	}
	return false, false
}

// wrong is that the mark of the spec is one by mistake, and a line says why.
func (m *marker) wrong(path []string) bool {
	return slices.ContainsFunc(about(m.provider, path[len(path)-1]), func(l Line) bool { return l.Why != "" && l.Is(m.typeName, path...) })
}

// object is that a line for this type says that all of an object is a secret.
func (m *marker) object(path []string) bool {
	return slices.ContainsFunc(about(m.provider, path[len(path)-1]), func(l Line) bool { return l.Secret && l.Type != "*" && l.Is(m.typeName, path...) })
}

// sounds decides by the lists and the name. The value of a type like enrollment_token is
// one by the name of the type.
func (m *marker) sounds(path []string) bool {
	secret, decided := m.listed(path)
	if !decided && uschema.SoundsSecret(append([]string{m.typeName}, path...)...) {
		m.undecided = append(m.undecided, strings.Join(path, "."))
		return true
	}
	return secret
}

// mark is Mark for what is in one object. With whole it is all secret.
//
// A number or a flag is never one: how many tokens, or whether there is a password.
// Nobody could give it either, because a declared secret is a text. One of a few words
// that the spec lists is none either, such as the kind of a login. So it isn't the
// object that is marked, but what is in it.
func (m *marker) mark(attrs []*tfprotov6.SchemaAttribute, above []string, trees []names.Tree, whole bool) []*tfprotov6.SchemaAttribute {
	out := slices.Clone(attrs)
	for i, a := range attrs {
		path, here := append(slices.Clip(above), a.Name), names.Called(trees, a.Name)
		one := *a
		says := whole || slices.ContainsFunc(here, func(n *names.Name) bool { return n.Secret })
		_, decided := m.listed(path)
		switch {
		case a.NestedType != nil:
			in := m.mark(a.NestedType.Attributes, path, names.Within(here), says || m.object(path))
			if slices.Equal(in, a.NestedType.Attributes) {
				continue
			}
			nested := *a.NestedType
			nested.Attributes, one.NestedType = in, &nested
		case a.Type.Is(tftypes.Bool) || a.Type.Is(tftypes.Number) || says && len(here) > 0 && !slices.ContainsFunc(here, func(n *names.Name) bool { return !n.Listed }):
			continue
		case says:
			one.Sensitive = !m.wrong(path)
		default:
			one.Sensitive = m.sounds(path) || !decided && m.open(path, here)
		}
		if one.Sensitive || one.NestedType != a.NestedType {
			out[i] = &one
		}
	}
	return out
}

// open is that there can be a secret in a value that the schema leaves open.
func (m *marker) open(path []string, here []*names.Name) bool {
	found := false
	for _, n := range here {
		for _, in := range n.Open {
			if in.Secret || m.sounds(append(slices.Clip(path), strings.Split(in.Path, ".")...)) {
				found = true
			}
		}
	}
	return found
}
