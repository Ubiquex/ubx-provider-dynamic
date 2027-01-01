package circle

import (
	"path/filepath"
	"testing"

	"github.com/ubiquex/ubx-provider-dynamic/internal/published"
	"github.com/ubiquex/ubx-provider-dynamic/internal/snapshot"
)

// The engine finds a thing with what identity.json has for its type. Without it a
// DNS record of Cloudflare can't be deleted to the end. So each of the eight has the
// file, with every type that is offered and no other.
func TestIdentityOfEveryType(t *testing.T) {
	for _, one := range published.All() {
		t.Run(one.Name, func(t *testing.T) {
			t.Parallel()
			snap, err := snapshot.LoadSplit(published.Dir(t, one.Name))
			if err != nil {
				t.Fatal(err)
			}
			tried, err := readTable(filepath.Join("testdata", one.Name+".txt"))
			if err != nil {
				t.Fatal(err)
			}
			for name := range tried {
				if len(snap.Identity[name]) == 0 {
					t.Errorf("identity.json has nothing for %s", name)
				}
			}
			for name := range snap.Identity {
				if _, offered := tried[name]; !offered {
					t.Errorf("identity.json has %s, which isn't offered", name)
				}
			}
		})
	}
}
