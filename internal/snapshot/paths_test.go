package snapshot

import (
	"errors"
	"strings"
	"testing"

	"github.com/ubiquex/ubx-provider-dynamic/internal/config"
)

// groupOf is a group with a member for each specification.
func groupOf(t *testing.T, specs map[string]string) (map[string]*MemberSnapshot, *Snapshot, error) {
	t.Helper()
	members, levels := map[string]*MemberSnapshot{}, map[string]ChangeLevel{}
	for name, spec := range specs {
		m, _, level, err := GenerateOpenAPIMember(name, "one", serveSpec(t, spec), ModeResource, config.Provider{BaseURL: "https://api.one.example"}, nil)
		if err != nil {
			t.Fatal(err)
		}
		members[name], levels[name] = m, level
	}
	snap, err := AssembleGroup("one", nil, members, levels, nil)
	return members, snap, err
}

// Two specifications with the same address are one type, and the newer one has
// it. The other one isn't gone without a word.
func TestTheSameAddressInTwoSpecifications(t *testing.T) {
	newer := strings.Replace(thingSpec, `"version": "1"`, `"version": "2"`, 1)
	for _, specs := range []map[string]string{{"a": thingSpec, "b": newer}, {"a": newer, "b": thingSpec}} {
		_, snap, err := groupOf(t, specs)
		if err != nil {
			t.Fatal(err)
		}
		want := "a"
		if specs["b"] == newer {
			want = "b"
		}
		types, _, from, err := MergeOpenAPIGroup(snap)
		if err != nil {
			t.Fatal(err)
		}
		if len(types) != 1 || from["one_o_thing"] != want {
			t.Errorf("the type is from %v, want %s", from, want)
		}
		paths, err := Paths(snap)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range paths {
			if (p.Why == "") != (p.Member == want) {
				t.Errorf("%s in %s: %q", p.Path, p.Member, p.Why)
			}
		}
		if len(paths) != 2 {
			t.Errorf("there are %d paths, want 2: %+v", len(paths), paths)
		}
	}
}

// Two things with one name fail the generation. Nothing chooses one of them.
func TestTwoTypesWithOneName(t *testing.T) {
	other := strings.ReplaceAll(thingSpec, "/o/{owner}/things", "/o/things")
	specs := map[string]string{"a": thingSpec, "b": strings.ReplaceAll(other, `{"name": "owner", "in": "path", "required": true, "schema": {"type": "string"}}`, `{"name": "page", "in": "query", "schema": {"type": "string"}}`)}
	members, _, err := groupOf(t, specs)
	if !errors.Is(err, ErrDuplicateWireType) || !strings.Contains(err.Error(), "one_o_thing") {
		t.Errorf("the generation says %v", err)
	}
	if _, err := Paths(&Snapshot{Provider: "one", Members: members}); !errors.Is(err, ErrDuplicateWireType) {
		t.Errorf("Paths says %v", err)
	}
}
