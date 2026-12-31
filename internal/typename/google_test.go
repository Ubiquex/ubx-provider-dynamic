package typename

import (
	"slices"
	"testing"
)

func TestTheNamesOfGoogle(t *testing.T) {
	for address, want := range map[string][]string{
		// The API, and none of the words that only say where the thing is.
		"//run.googleapis.com/v2/projects/{}/locations/{}/services/{}":          {"google_run_service", "google_run_location_service"},
		"//compute.googleapis.com/compute/v1/projects/{}/zones/{}/instances/{}": {"google_compute_instance"},
		"//storage.googleapis.com/storage/v1/b/{}":                              {"google_storage_bucket"},
		// Two places have the same thing, and each name after the first says its own.
		"//compute.googleapis.com/compute/v1/projects/{}/regions/{}/addresses/{}": {"google_compute_address", "google_compute_region_address"},
		"//compute.googleapis.com/compute/v1/projects/{}/global/addresses/{}":     {"google_compute_address", "google_compute_global_address"},
		// A version that isn't stable is in every name.
		"//run.googleapis.com/v1beta1/projects/{}/locations/{}/services/{}":     {"google_run_v1beta1_service"},
		"//compute.googleapis.com/compute/beta/projects/{}/global/addresses/{}": {"google_compute_beta_address"},
	} {
		got := Names("google_any", address)
		for _, w := range want {
			if !slices.Contains(got, w) {
				t.Errorf("%s has the names %v, and not %s", address, got, w)
			}
		}
		if got[0] != want[0] {
			t.Errorf("the shortest name of %s is %s, want %s", address, got[0], want[0])
		}
	}
	for path, want := range map[string]string{
		"//dataflow.googleapis.com/v1b3/projects/{}/jobs/{}": "v1b3", "//compute.googleapis.com/compute/beta/projects/{}": "beta", "//a.googleapis.com/v1p1beta1/b/{}": "v1p1beta1", "/beta/{}": "",
	} {
		if got := Version(path); got != want {
			t.Errorf("the version in %s is %q, want %q", path, got, want)
		}
	}
	if Apart("//a.googleapis.com/v1/projects/{}/b/{}") || !Apart("//a.googleapis.com/v1/organizations/{}/b/{}") || Apart("/organizations/{}/b/{}") {
		t.Error("only what belongs to no project is apart")
	}
}

// The names that stay, for what people use most. Somebody has chosen which place
// has the short one.
func TestWhichPlaceHasTheShortName(t *testing.T) {
	f := FixedNames("google")
	for address, want := range map[string]string{
		"//compute.googleapis.com/compute/v1/projects/{}/regions/{}/addresses/{}":       "google_compute_address",
		"//compute.googleapis.com/compute/v1/projects/{}/global/addresses/{}":           "google_compute_global_address",
		"//compute.googleapis.com/compute/v1/projects/{}/zones/{}/disks/{}":             "google_compute_disk",
		"//compute.googleapis.com/compute/v1/projects/{}/regions/{}/disks/{}":           "google_compute_region_disk",
		"//compute.googleapis.com/compute/v1/projects/{}/global/backendServices/{}":     "google_compute_backend_service",
		"//compute.googleapis.com/compute/v1/projects/{}/regions/{}/backendServices/{}": "google_compute_region_backend_service",
		"//container.googleapis.com/v1/projects/{}/locations/{}/clusters/{}":            "google_container_cluster",
		"//secretmanager.googleapis.com/v1/projects/{}/secrets/{}":                      "google_secret_manager_secret",
		"//compute.googleapis.com/compute/v1/projects/{}/regions/{}/vpnGateways/{}":     "google_compute_ha_vpn_gateway",
		"//compute.googleapis.com/compute/v1/locations/global/firewallPolicies/{}":      "google_compute_firewall_policy",
		"//compute.googleapis.com/compute/v1/projects/{}/global/firewallPolicies/{}":    "google_compute_network_firewall_policy",
		"//cloudresourcemanager.googleapis.com/v3/folders/{}":                           "google_resource_manager_folder",
	} {
		if got := f.At(address); got != want {
			t.Errorf("%s is %q, want %q", address, got, want)
		}
	}
}
