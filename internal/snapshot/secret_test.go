package snapshot

import (
	"strings"
	"testing"

	"github.com/ubiquex/ubx-provider-dynamic/internal/config"
)

// A new attribute that sounds like a secret stops the generation until somebody has
// put it on a list. It names every one of them, with its type.
func TestAnUndecidedNameFailsTheGeneration(t *testing.T) {
	for _, c := range []struct{ added, want string }{
		{`"size": {"type": "integer"}, "tokenUrl": {"type": "string"}, "maxTokens": {"type": "integer"}`, ""},
		{`"word": {"type": "string", "format": "password"}`, ""}, // the spec has decided it
		{`"adminPassword": {"type": "string"}`, ""},              // all.txt has
		{`"doorToken": {"type": "string"}`, "widgetco_widget\tdoor_token"},
		{`"deep": {"type": "array", "items": {"type": "object", "properties": {"secretWord": {"type": "string"}}}}`, "widgetco_widget\tdeep.secret_word"},
	} {
		spec := strings.Replace(widgetSpecV1, `"name": {"type": "string"}}`, `"name": {"type": "string"}, `+c.added+`}`, 1)
		member, _, _, err := GenerateOpenAPIMember("widgetco", "widgetco", serveSpec(t, spec), config.Provider{BaseURL: "https://api.widgetco.example"}, nil)
		if err != nil {
			t.Fatal(err)
		}
		_, err = AssembleGroup("widgetco", nil, map[string]*MemberSnapshot{"widgetco": member}, map[string]ChangeLevel{"widgetco": Minor}, nil)
		if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("with %s the error is %v, want %q", c.added, err, c.want)
		}
	}
}
