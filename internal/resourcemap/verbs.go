package resourcemap

import "strings"

// madeWords are in the name of an operation that makes something. addorupdate is
// GitHub's add-or-update, which has no "create" in it. Words like enable, subscribe
// and deploy aren't here: in the real specs they do something with what is there
// already, or are nouns.
var madeWords = []string{"create", "addorupdate", "restore", "undelete", "import", "provision", "initiate"}

// saysItMakes is whether the name of an operation says that it makes something. It
// counts only for an operation on the path of the thing itself (create.go).
//
// The name is split where its writer put a sign between two words, as in Azure's
// PrivateStore_CreateOrUpdate. A hyphen is no such sign, because GitHub writes one
// name as add-or-update. To recreate something is no create.
func saysItMakes(operation string) bool {
	parts := strings.FieldsFunc(strings.ReplaceAll(strings.ToLower(operation), "-", ""), func(r rune) bool { return r < 'a' || r > 'z' })
	for _, part := range parts {
		part = strings.ReplaceAll(part, "recreate", "")
		for _, word := range madeWords {
			if strings.Contains(part, word) {
				return true
			}
		}
	}
	return false
}

// notKept are nouns of something that an API answers with and doesn't keep: a
// report, a check, a list of what has happened, the places there are. quota alone
// isn't here, because somebody has written it.
var notKept = []string{
	"watch", "operation", "operation_status", "long_running_operation", "async_operation",
	"execution", "event", "activity", "activity_log", "audit_log", "log_entry", "history",
	"name_availability", "sku_availability", "estimate", "estimation", "usage", "cost", "validation",
	"capability", "capabilities", "eligibility", "compatibility",
	"location", "region", "zone", "availability_zone",
}

// isKept is whether a noun is none of these, in the singular or the plural.
func isKept(noun string) bool {
	for _, word := range notKept {
		for _, n := range []string{noun, strings.TrimSuffix(noun, "s")} {
			if strings.Contains("_"+n+"_", "_"+word+"_") {
				return false
			}
		}
	}
	return true
}
