package circle

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ubiquex/ubx-provider-dynamic/internal/snapshot"
	"github.com/ubiquex/ubx-provider-dynamic/internal/standin"
)

// lookedAt are the types where the provider and the stand-in say something else
// about who gives the ID, or where the answer has it. Somebody has read the
// spec for each, and says here who is right.
var lookedAt = map[string]string{
	"cloudflare_aaa_silence_components_schemas_response_collection": "the provider: the create takes a list and its answer has no ID",
	"cloudflare_lists_list_response_collection":                     "the stand-in: the spec has result twice in an allOf, and the provider reads the one without properties. That goes away when both are joined, the second part of UBI-400",
	"cloudflare_user":        "neither: the create takes a list of names and makes them all, so the user gives them",
	"cloudflare_user_schema": "the stand-in: it is schema_id in result.schema. The create takes a file, which can't be sent",
	"datadog_historical_metrics_configuration_response": "the stand-in: the id in data is the name of a metric. The user writes it with both",
	"datadog_service_definition_get_response":           "the provider: {service_name} is dd-service in the body, and data.id is something else. The user writes it",
}

// TestWhoGivesTheID compares the rule of the provider with the one of the
// stand-in, for every type that is made from an OpenAPI spec. They don't share
// code. If one of them is wrong about a new type, this fails until somebody has
// read the spec.
func TestWhoGivesTheID(t *testing.T) {
	dir := os.Getenv("UBX_SCHEMAS")
	if dir == "" {
		t.Skip("UBX_SCHEMAS isn't set. scripts/fetch-schemas.sh fetches them")
	}
	for _, provider := range []string{"github", "datadog", "cloudflare", "digitalocean", "azure", "kubernetes"} {
		t.Run(provider, func(t *testing.T) {
			t.Parallel()
			snap, err := snapshot.LoadSplit(filepath.Join(dir, provider))
			if err != nil {
				t.Fatal(err)
			}
			types, _, from, err := snapshot.MergeOpenAPIGroup(snap)
			if err != nil {
				t.Fatal(err)
			}
			apis := map[string]*standin.Standin{}
			seen := 0
			for _, name := range slices.Sorted(keys(types)) {
				rt, member := types[name], from[name]
				if apis[member] == nil {
					spec, err := standin.Read(snap.Members[member].RawSpec)
					if err != nil {
						t.Fatal(err)
					}
					apis[member] = standin.New(spec)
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
			t.Logf("%d types, %d looked at", len(types), seen)
		})
	}
}
