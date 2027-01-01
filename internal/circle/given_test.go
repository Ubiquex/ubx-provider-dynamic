package circle

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/ubiquex/ubx-provider-dynamic/internal/published"
	uschema "github.com/ubiquex/ubx-provider-dynamic/internal/schema"
	"github.com/ubiquex/ubx-provider-dynamic/internal/snapshot"
	"github.com/ubiquex/ubx-provider-dynamic/internal/standin"
)

// lookedAt are the types where the provider and the stand-in say something else
// about who gives the ID, or where the answer has it. Somebody has read the
// spec for each, and says here who is right.
var lookedAt = map[string]string{
	"azure_insights_component_export_configuration": "the stand-in: the create answers with a list of all of them, and nothing says which one is new",
}

// TestWhoGivesTheID compares the rule of the provider with the one of the
// stand-in, for every type that is made from an OpenAPI spec or a Discovery
// document. They don't share code. If one of them is wrong about a new type, this
// fails until somebody has read the spec. If the user names the thing in the body, that is the only place
// where the name is written.
func TestWhoGivesTheID(t *testing.T) {
	for _, provider := range []string{"github", "datadog", "cloudflare", "digitalocean", "azure", "kubernetes", "google"} {
		t.Run(provider, func(t *testing.T) {
			t.Parallel()
			snap, err := snapshot.LoadSplit(published.Dir(t, provider))
			if err != nil {
				t.Fatal(err)
			}
			types, from, err := snapshot.MergeOpenAPIGroup(snap)
			if err != nil {
				t.Fatal(err)
			}
			apis := map[string]*standin.Standin{}
			seen, names := 0, 0
			for _, name := range slices.Sorted(keys(types)) {
				rt, member := types[name], from[name]
				if apis[member] == nil {
					read := standin.Read
					if provider == "google" {
						read = standin.ReadDiscovery
					}
					spec, err := read(snap.Members[member].RawSpec)
					if err != nil {
						t.Fatal(err)
					}
					apis[member] = standin.New(spec)
				}
				if apis[member].Guarded(rt.ReadPath) {
					continue // a right has no ID
				}
				in, err := apis[member].Smallest(rt.CreateMethod, rt.CreatePath, rt.ReadPath)
				if err != nil {
					t.Errorf("%s: %v", name, err)
					continue
				}
				who, at := rt.WhoGivesTheID()
				says := strings.TrimSpace(who + " " + strings.Join(at, "."))
				other := strings.TrimSpace(map[standin.Giver]string{standin.ByAPI: "api", standin.Unsaid: "unsaid"}[in.Giver] + " " + strings.Join(in.At, "."))
				if in.Giver != standin.ByAPI {
					other = fmt.Sprint(map[bool]string{true: "unsaid", false: "user"}[in.Giver == standin.Unsaid])
				}
				if in.Giver == standin.ByBody && len(in.At) > 0 {
					names++
					once := strings.Join(snaked(in.At), ".")
					if got := rt.Address(); got[len(got)-1] != once {
						t.Errorf("%s: the user writes its name in %s, and the address is made from %s", name, once, got[len(got)-1])
					}
				}
				why, known := lookedAt[name]
				if says != other && !known {
					t.Errorf("%s, %s %s: the provider says %q and the stand-in %q. Look at the spec, and write down who is right", name, rt.CreateMethod, rt.CreatePath, says, other)
				}
				if known {
					seen++
					if says == other {
						t.Errorf("%s: both say %q now, so it doesn't belong in lookedAt (%s)", name, says, why)
					}
				}
			}
			for name := range lookedAt {
				if strings.HasPrefix(name, provider+"_") && types[name] == nil {
					t.Errorf("%s in lookedAt isn't a type", name)
				}
			}
			t.Logf("%d types, %d looked at, %d named in the body", len(types), seen, names)
		})
	}
}

func snaked(path []string) (out []string) {
	for _, s := range path {
		out = append(out, uschema.ToSnakeCase(s))
	}
	return out
}
