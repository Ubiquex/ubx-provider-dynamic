package dynserver

import (
	"strings"
	"testing"
)

// What a thing has depends on its kind, and so does what can be sent. The
// schema says neither: there an attribute is one for all kinds.
func TestTheKindSaysWhatCanBeSent(t *testing.T) {
	const rule = `{"$ref": "#/components/schemas/Rule"}`
	spec := strings.TrimSuffix(one(rule, "", rule), "}") + `, "components": {"schemas": {
		"Rule": {"type": "object", "discriminator": {"propertyName": "ruleKind"}, "properties": {"ruleKind": {"type": "string"}, "note": {"type": "string"}}},
		"FusionRule": {"x-ms-discriminator-value": "Fusion", "allOf": [` + rule + `], "properties": {"riskLevel": {"type": "string", "readOnly": true}}},
		"PlannedRule": {"x-ms-discriminator-value": "Planned", "allOf": [` + rule + `], "properties": {"riskLevel": {"type": "string"}}}}}}`
	for kind, sent := range map[string]string{
		"Fusion":  `{"ruleKind": "Fusion", "note": "b"}`,
		"Planned": `{"ruleKind": "Planned", "note": "b", "riskLevel": "High"}`,
	} {
		x := newAPI(t, spec)
		has := object{"thing": "a", "rule_kind": kind, "note": "a", "risk_level": "High"}
		x.answers(200, `{"ruleKind": "`+kind+`", "note": "b", "riskLevel": "High"}`)
		x.must(has, x.with(has, object{"note": "b"}))
		x.was(request{"PUT", "/things/a", sent})
	}
}
