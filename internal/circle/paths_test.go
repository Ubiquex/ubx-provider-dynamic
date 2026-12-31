package circle

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ubiquex/ubx-provider-dynamic/internal/published"
	"github.com/ubiquex/ubx-provider-dynamic/internal/snapshot"
	"github.com/ubiquex/ubx-provider-dynamic/internal/typename"
)

// overPaths calls f for each provider whose types are named by their address,
// with every path of its specs.
func overPaths(t *testing.T, f func(*testing.T, published.Snapshot, []snapshot.Path)) {
	for _, one := range published.All() {
		if len(typename.FixedNames(one.Name).Lines) == 0 {
			continue // AWS names its types itself, and Google has no client yet
		}
		t.Run(one.Name, func(t *testing.T) {
			t.Parallel()
			dir := published.Dir(t, one.Name)
			read, _ := readPaths.LoadOrStore(one.Name, sync.OnceValues(func() ([]snapshot.Path, error) {
				snap, err := snapshot.LoadSplit(dir)
				if err != nil {
					return nil, err
				}
				return snapshot.Paths(snap)
			}))
			paths, err := read.(func() ([]snapshot.Path, error))()
			if err != nil {
				t.Fatal(err)
			}
			f(t, one, paths)
		})
	}
}

var readPaths sync.Map // the name of a provider -> its paths

// TestPaths looks at every path of the specs that can be read and deleted. It is
// one of the types in <provider>.txt, or it is in <provider>-paths.txt with the
// reason. So nothing goes missing without somebody seeing it.
func TestPaths(t *testing.T) {
	overPaths(t, func(t *testing.T, one published.Snapshot, paths []snapshot.Path) {
		file := filepath.Join("testdata", one.Name+"-paths.txt")
		table := pathTable(one, paths)
		if *update {
			if err := os.WriteFile(file, table, 0o644); err != nil {
				t.Fatal(err)
			}
			return
		}
		if want, err := os.ReadFile(file); err != nil || !bytes.Equal(want, table) {
			t.Errorf("%s isn't what the specs say now (%v). Call the test with -update, and look at what changed", file, err)
		}

		tried, err := readTable(filepath.Join("testdata", one.Name+".txt"))
		if err != nil {
			t.Fatal(err)
		}
		offered := map[string]bool{}
		for _, p := range paths {
			if p.Why != "" {
				continue
			}
			offered[p.Type] = true
			if _, ok := tried[p.Type]; !ok {
				t.Errorf("%s at %s isn't in the results, and nothing says why", p.Type, p.Path)
			}
		}
		for name := range tried {
			if !offered[name] {
				t.Errorf("%s is in the results, and no path has it", name)
			}
		}
	})
}

// pathTable is the file with the paths that have no type.
func pathTable(one published.Snapshot, paths []snapshot.Path) []byte {
	var lines []string
	all := 0
	for _, p := range paths {
		if !p.Deletes {
			continue
		}
		all++
		if p.Why != "" {
			lines = append(lines, strings.Join([]string{p.Path, p.Member, p.Type, p.Why}, "\t")+"\n")
		}
	}
	slices.Sort(lines)
	return fmt.Appendf(nil, "# %s %s: %d paths can be read and deleted. %d have a type that is offered, and these %d don't.\n"+
		"# path, member, the name of the type if it has one, and why. go test ./internal/circle -run Paths -update writes this file.\n%s",
		one.Name, one.Version, all, all-len(lines), len(lines), strings.Join(lines, ""))
}
