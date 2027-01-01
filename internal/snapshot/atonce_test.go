package snapshot

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/ubiquex/ubx-provider-dynamic/internal/published"
)

// What is made of a member doesn't depend on the others that are read at the same
// time.
func TestMembersLoadedAtOnceAreAsAlone(t *testing.T) {
	for _, name := range []string{"datadog", "digitalocean", "kubernetes"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			snap, err := LoadSplit(published.Dir(t, name))
			if err != nil {
				t.Fatal(err)
			}
			all, from, err := MergeOpenAPIGroup(snap)
			if err != nil || len(all) == 0 {
				t.Fatalf("%d types, %v", len(all), err)
			}
			alone := 0
			for member, m := range snap.Members {
				types, err := LoadOpenAPIMember(member, m)
				if err != nil {
					t.Fatal(err)
				}
				for typ, rt := range types {
					if from[typ] != member {
						continue // it is in another member too, and that one is used
					}
					alone++
					if !reflect.DeepEqual(all[typ].Schema, rt.Schema) {
						t.Errorf("%s has another schema", typ)
					}
				}
			}
			if alone != len(all) {
				t.Errorf("%d types, and %d alone", len(all), alone)
			}
		})
	}
}

// Of many members that can't be read it is always the same one that the error is
// about.
func TestTheFirstErrorIsAlwaysTheSame(t *testing.T) {
	snap := &Snapshot{Provider: "many", Members: map[string]*MemberSnapshot{}}
	for i := range 40 {
		snap.Members[fmt.Sprintf("many_%02d", i)] = &MemberSnapshot{SchemaSource: SchemaSourceOpenAPI, RawSpec: json.RawMessage(fmt.Sprintf(`{"not": %d, "paths": 1}`, i))}
	}
	for range 20 {
		if _, _, err := MergeOpenAPIGroup(snap); err == nil || !strings.Contains(err.Error(), "many_00") {
			t.Fatalf("got %v", err)
		}
	}
}
