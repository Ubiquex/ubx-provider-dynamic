package snapshot

import (
	"cmp"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/ubiquex/ubx-provider-dynamic/internal/openapi"
	"github.com/ubiquex/ubx-provider-dynamic/internal/published"
	"github.com/ubiquex/ubx-provider-dynamic/internal/resourcemap"
)

// TestSameTypesAtEveryStart looks a hundred times for the types and their
// operations in the specs that ubx's own providers are published with. A
// provider does it at each start.
//
//	scripts/fetch-schemas.sh <dir>
//	UBX_SCHEMAS=<dir> go test ./internal/snapshot -run SameTypes
func TestSameTypesAtEveryStart(t *testing.T) {
	const reads, starts = 4, 25 // a spec is read that often, and the types looked for that often in each
	for _, name := range []string{"github", "datadog", "cloudflare", "digitalocean", "azure", "kubernetes"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			snap, err := LoadSplit(published.Dir(t, name))
			if err != nil {
				t.Fatal(err)
			}
			var mu sync.Mutex
			types := 0
			var wg sync.WaitGroup
			slots := make(chan struct{}, 4)
			for member, m := range snap.Members {
				if m.SchemaSource != SchemaSourceOpenAPI || m.Mode != ModeResource {
					continue
				}
				wg.Go(func() {
					slots <- struct{}{}
					defer func() { <-slots }()
					first := ""
					for i := range reads {
						doc, err := openapi.Parse(m.RawSpec, nil)
						if err != nil {
							t.Error(err)
							return
						}
						for j := range starts {
							all, _, err := resourcemap.Discover(doc, cmp.Or(m.WireName, member))
							if err != nil {
								t.Error(err)
								return
							}
							var got strings.Builder
							for _, r := range all {
								fmt.Fprintln(&got, r.TypeName, r.ReadPath, r.CreateMethod, r.CreatePath, r.UpdateMethod, r.DeleteOperation != nil)
							}
							if first == "" {
								first = got.String()
								mu.Lock()
								types += len(all)
								mu.Unlock()
							} else if got.String() != first {
								t.Errorf("%s: start %d has other types or operations than the first", member, i*starts+j)
								return
							}
						}
					}
				})
			}
			wg.Wait()
			if types == 0 {
				t.Error("no types at all")
			}
		})
	}
}
