package resourcemap

import "testing"

func TestSaysItMakes(t *testing.T) {
	for name, want := range map[string]bool{
		"restore":        true,
		"initiateBackup": true,
		"SqlPoolVulnerabilityAssessmentScans_InitiateScan": true,
		"repos/create-or-update-file-contents":             true,
		"packages/restore-package-for-user":                true,
		"ragFiles.import":                                  true,
		"Databases_Create":                                 true,
		"recreateOrCreateWidget":                           true,
		"PrivateStore_CreateOrUpdate":                      true, // storecreate has a recreate in it
		"teams/add-or-update-repo-permissions-in-org":      true,
		"enable":                        false,
		"moveDisk":                      false,
		"setIamPolicy":                  false,
		"PurgeDeleted":                  false,
		"batchGet":                      false,
		"downloadRecreateInstallScript": false,
		"recreateInstances":             false,
	} {
		if got := saysItMakes(name); got != want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

func TestIsKept(t *testing.T) {
	for noun, want := range map[string]bool{
		"operation": false, "operations": false, "pipeline_execution": false, "audit_log": false,
		"name_availability": false, "usage_quotas_list_response": false, "quota_estimate": false, "chaos_availability_zone_target": false,
		"instance": true, "metric": true, "freezone": true, "zonefile": true,
		"quota": true, "resource_quota": true, "volume_quota_rule": true,
	} {
		if got := isKept(noun); got != want {
			t.Errorf("%s: %v", noun, got)
		}
	}
}
