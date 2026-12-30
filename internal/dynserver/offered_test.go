package dynserver

import (
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"

	"github.com/ubiquex/ubx-provider-dynamic/internal/config"
	"github.com/ubiquex/ubx-provider-dynamic/internal/openapi"
)

// ubx would say that a thing without a delete is gone, and it is still there. So
// there is no such type, and whoever asks for one hears why.
func TestATypeWithoutADeleteIsNotOffered(t *testing.T) {
	spec := strings.Replace(one(thing(vm), "", thing(vm)), `"delete"`, `"x-delete"`, 1)
	doc, err := openapi.Parse([]byte(spec), nil)
	if err != nil {
		t.Fatal(err)
	}
	built, notes, err := Build(doc, "test", config.Provider{})
	if err != nil || len(built) != 0 {
		t.Fatalf("%d types are offered, and the error is %v", len(built), err)
	}
	const why = "the API has no way to delete it"
	if !slices.ContainsFunc(notes, func(n string) bool { return strings.Contains(n, "test_thing: not offered, because "+why) }) {
		t.Errorf("no note says why: %q", notes)
	}
	s := &Server{ProviderName: "test", NotOffered: func(typeName string) string {
		if typeName == "test_thing" {
			return why
		}
		return ""
	}}
	for typeName, want := range map[string]string{"test_thing": why, "test_other": `unknown resource type "test_other"`} {
		resp, err := s.PlanResourceChange(t.Context(), &tfprotov6.PlanResourceChangeRequest{TypeName: typeName})
		if err != nil || len(resp.Diagnostics) != 1 || !strings.HasSuffix(strings.TrimSuffix(resp.Diagnostics[0].Detail, ", so it can't be managed"), want) {
			t.Errorf("%s: %+v, %v", typeName, resp, err)
		}
	}
}
