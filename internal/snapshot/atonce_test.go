package snapshot

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/ubiquex/ubx-provider-dynamic/internal/published"
)

// What is made of a member doesn't depend on the others, nor on which of the two
// members of a specification is read first.
func TestMembersLoadedAtOnceAreAsAlone(t *testing.T) {
	for _, name := range []string{"digitalocean", "kubernetes"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			snap, err := LoadSplit(published.Dir(t, name))
			if err != nil {
				t.Fatal(err)
			}
			for member, got := range loadMembers(snap) {
				if got.err != nil {
					t.Fatal(got.err)
				}
				resources, dataSources, err := LoadOpenAPIMember(member, snap.Members[member])
				if err != nil {
					t.Fatal(err)
				}
				if len(got.resources)+len(got.dataSources) == 0 || len(got.resources) != len(resources) || len(got.dataSources) != len(dataSources) {
					t.Errorf("%s has %d and %d types, and %d and %d alone", member, len(got.resources), len(got.dataSources), len(resources), len(dataSources))
				}
				for typ, rt := range resources {
					if !reflect.DeepEqual(got.resources[typ].Schema, rt.Schema) {
						t.Errorf("%s has another schema", typ)
					}
				}
				for typ, ds := range dataSources {
					if !reflect.DeepEqual(got.dataSources[typ].Schema, ds.Schema) {
						t.Errorf("the data source %s has another schema", typ)
					}
				}
			}
		})
	}
}

// Of many members that can't be read it is always the same one that the error is
// about.
func TestTheFirstErrorIsAlwaysTheSame(t *testing.T) {
	snap := &Snapshot{Provider: "many", Members: map[string]*MemberSnapshot{}}
	for i := range 40 {
		snap.Members[fmt.Sprintf("many_%02d", i)] = &MemberSnapshot{SchemaSource: SchemaSourceOpenAPI, Mode: ModeResource, RawSpec: json.RawMessage(fmt.Sprintf(`{"not": %d, "paths": 1}`, i))}
	}
	for range 20 {
		if _, _, _, err := MergeOpenAPIGroup(snap); err == nil || !strings.Contains(err.Error(), "many_00") {
			t.Fatalf("got %v", err)
		}
	}
}
