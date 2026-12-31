package circle

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ubiquex/ubx-provider-dynamic/internal/published"
	"github.com/ubiquex/ubx-provider-dynamic/internal/snapshot"
	"github.com/ubiquex/ubx-provider-dynamic/internal/typename"
)

// TestNames is that a type keeps its name. internal/typename/names has them all,
// and what is there counts in the code too. So a new version of a spec can't
// rename a type, and one that takes a type away or gives it another address
// fails here. What is new has to be written down: -update does that, and it
// changes no line that is there.
func TestNames(t *testing.T) {
	overPaths(t, func(t *testing.T, one published.Snapshot, paths []snapshot.Path) {
		add, gone := compareNames(typename.FixedNames(one.Name), paths)
		for _, l := range gone {
			t.Errorf("%s was at %s, and nothing can be read there now. Ledgers have this name. If the thing has another address now, give that one the name in internal/typename/names, and if it is gone, write %s behind the line and say so in the pull request", l.Name, l.Address, typename.Gone)
		}
		if *update {
			if err := addNames(filepath.Join("..", "typename", "names", one.Name+".txt"), add); err != nil {
				t.Fatal(err)
			}
			return
		}
		for _, l := range add {
			t.Errorf("%s at %s is new. Look at the name, because it stays. If it is a good one, call the test with -update", l.Name, l.Address)
		}
	})
}

// compareNames has the types that no line is there for yet, and the lines that
// no path is there for any more.
func compareNames(f *typename.Fixed, paths []snapshot.Path) (add, gone []typename.Line) {
	there := map[string]bool{}
	for _, p := range paths {
		address := p.Address
		there[strings.ToLower(address)] = true
		if p.Type == "" || !p.Deletes || f.At(address) != "" {
			continue
		}
		l := typename.Line{Name: p.Type, Address: address}
		if p.Type != p.Names[0] {
			l.Why = "place"
			if v := typename.Version(p.Address); v != "" && strings.Contains(p.Type+"_", "_"+v+"_") {
				l.Why = "version"
			}
		}
		add = append(add, l)
	}
	for _, l := range f.Lines {
		if !there[strings.ToLower(l.Address)] && l.Why != typename.Gone {
			gone = append(gone, l)
		}
	}
	return add, gone
}

// addNames writes lines into a file of names, and leaves the ones there as they
// are.
func addNames(file string, add []typename.Line) error {
	raw, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	var head, lines []string
	for line := range strings.Lines(string(raw)) {
		if strings.HasPrefix(line, "#") {
			head = append(head, line)
		} else {
			lines = append(lines, line)
		}
	}
	for _, l := range add {
		lines = append(lines, strings.TrimRight(fmt.Sprintf("%s\t%s\t%s", l.Name, l.Address, l.Why), "\t")+"\n")
	}
	slices.Sort(lines)
	return os.WriteFile(file, []byte(strings.Join(slices.Concat(head, slices.Compact(lines)), "")), 0o644)
}

// The next version of a spec: one thing has the same address, one is new and
// comes first in the document, one is somewhere else and one is gone.
func TestCompareNames(t *testing.T) {
	f, err := typename.ParseFixed("one_thing\t/zones/{}/things/{}\none_box\t/boxes/{}\none_old\t/old/{}\n")
	if err != nil {
		t.Fatal(err)
	}
	add, gone := compareNames(f, []snapshot.Path{
		{Address: "/accounts/{}/things/{}", Deletes: true, Type: "one_account_thing", Names: []string{"one_thing", "one_account_thing"}},
		{Address: "/crates/boxes/{}", Deletes: true, Type: "one_crates_box", Names: []string{"one_crates_box"}},
		{Address: "/events/{}", Type: "one_event", Names: []string{"one_event"}},
		{Address: "/v1/old/{}", Deletes: true, Type: "one_v1_old", Names: []string{"one_old", "one_v1_old"}},
		{Address: "/Zones/{}/things/{}", Deletes: true, Type: "one_thing", Names: []string{"one_thing", "one_zone_thing"}},
	})
	if want := []typename.Line{{Name: "one_account_thing", Address: "/accounts/{}/things/{}", Why: "place"}, {Name: "one_crates_box", Address: "/crates/boxes/{}"}, {Name: "one_v1_old", Address: "/v1/old/{}", Why: "version"}}; !slices.Equal(add, want) {
		t.Errorf("new are %+v, want %+v", add, want)
	}
	if want := []typename.Line{{Name: "one_box", Address: "/boxes/{}"}, {Name: "one_old", Address: "/old/{}"}}; !slices.Equal(gone, want) {
		t.Errorf("gone are %+v, want %+v", gone, want)
	}

	// -update writes the new ones and leaves every line that is there.
	file := filepath.Join(t.TempDir(), "one.txt")
	if err := os.WriteFile(file, []byte("# head\none_box\t/boxes/{}\none_thing\t/zones/{}/things/{}\tknown\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := addNames(file, add); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(file)
	if want := "# head\none_account_thing\t/accounts/{}/things/{}\tplace\none_box\t/boxes/{}\none_crates_box\t/crates/boxes/{}\none_thing\t/zones/{}/things/{}\tknown\none_v1_old\t/v1/old/{}\tversion\n"; err != nil || string(got) != want {
		t.Errorf("the file is\n%s\nwant\n%s", got, want)
	}
}
