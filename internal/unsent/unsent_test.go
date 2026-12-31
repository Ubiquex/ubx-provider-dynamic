package unsent

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
)

// withMark in provider/provider.go of ubx reads this.
func TestTheMark(t *testing.T) {
	res, err := Refuse("a", "b")
	if err != nil {
		t.Fatal(err)
	}
	if string(res.Private) != `{"ubx":{"sent":false}}` {
		t.Errorf("ubx doesn't know %s", res.Private)
	}
	if len(res.Diagnostics) != 1 || res.Diagnostics[0].Severity != tfprotov6.DiagnosticSeverityError {
		t.Errorf("ubx reads it only beside an error: %+v", res.Diagnostics)
	}
}
