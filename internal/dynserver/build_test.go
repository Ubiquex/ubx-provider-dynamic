package dynserver

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// The answer has an owner that is an object, and the paths of the create and of
// the read have an {owner} that is a name. Both mean the same one, so the user
// gives it once. If the API has an owner_path of its own, the name gets a number
// and not another underscore: an SDK makes OwnerPath of owner_path_ too.
func TestAParameterUnderATakenName(t *testing.T) {
	noText := func(string) bool { return false }
	for want, attrs := range map[string][]*tfprotov6.SchemaAttribute{
		"owner_path":  {{Name: "owner", NestedType: &tfprotov6.SchemaObject{}}},
		"owner_path2": {{Name: "owner", NestedType: &tfprotov6.SchemaObject{}}, {Name: "owner_path", Type: tftypes.Bool}},
	} {
		n := len(attrs)
		for _, path := range []string{"read", "create"} {
			if got := ensurePathParamsPresent(&attrs, []string{"owner"}, noText)["owner"]; got != want {
				t.Errorf("the owner in the path of the %s is %q, want %q", path, got, want)
			}
		}
		if len(attrs) != n+1 {
			t.Errorf("%s: %d attributes were added", want, len(attrs)-n)
		}
	}
}
