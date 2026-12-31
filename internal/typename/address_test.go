package typename

import (
	"slices"
	"strings"
	"testing"
)

func TestNames(t *testing.T) {
	for _, c := range []struct {
		provider, path string
		want           []string
	}{
		// The place isn't in the short name, and the version isn't either.
		{"cloudflare", "/accounts/{account_id}/access/apps/{app_id}", []string{"cloudflare_access_app", "cloudflare_account_access_app"}},
		{"cloudflare", "/zones/{zone_id}/access/apps/{app_id}/policies/{policy_id}", []string{"cloudflare_access_app_policy", "cloudflare_zone_access_app_policy"}},
		{"datadog", "/api/v2/downtime/{downtime_id}", []string{"datadog_downtime", "datadog_v2_downtime"}},
		{"cloudflare", "/zones/{zone_id}", []string{"cloudflare_zone"}},
		{"github", "/repos/{owner}/{repo}", []string{"github_repository"}},
		{"github", "/orgs/{org}/teams/{team_slug}/repos/{owner}/{repo}", []string{"github_team_repository", "github_organization_team_repository"}},

		// A word that is there twice, and words that say nothing.
		{"cloudflare", "/accounts/{account_id}/firewall/access_rules/rules/{rule_id}", []string{"cloudflare_firewall_access_rule", "cloudflare_account_firewall_access_rule"}},
		{"cloudflare", "/accounts/{account_id}/workers/workers/{worker_id}", []string{"cloudflare_worker", "cloudflare_account_worker"}},
		{"datadog", "/api/v2/logs/config/archives/{archive_id}", []string{"datadog_logs_archive", "datadog_v2_logs_archive"}},

		// One of a thing, and the words that aren't in the plural.
		{"digitalocean", "/v2/kubernetes/clusters/{cluster_id}", []string{"digitalocean_kubernetes_cluster", "digitalocean_v2_kubernetes_cluster"}},
		{"digitalocean", "/v2/nfs/{nfs_id}", []string{"digitalocean_nfs", "digitalocean_v2_nfs"}},
		{"datadog", "/api/v2/integration/ms-teams/configuration/tenant-based-handles/{handle_id}", []string{"datadog_integration_ms_teams_tenant_based_handle", "datadog_v2_integration_ms_teams_tenant_based_handle"}},
		{"one", "/statuses/{id}", []string{"one_status"}},
		{"one", "/boxes/{id}/addresses/{address}", []string{"one_box_address"}},

		// The official types of Azure, whichever member they are in.
		{"azure_network_virtualnetwork", azureGroup + "Microsoft.Network/virtualNetworks/{a}/subnets/{b}", []string{"azure_network_virtual_network_subnet", "azure_network_resource_group_virtual_network_subnet"}},
		{"azure_storage_openapi", azureGroup + "Microsoft.Storage/storageAccounts/{a}", []string{"azure_storage_account", "azure_storage_resource_group_storage_account"}},
		{"azure_storage_blob", azureGroup + "Microsoft.Storage/storageAccounts/{a}/blobServices/default/containers/{c}", []string{"azure_storage_account_blob_service_container", "azure_storage_resource_group_storage_account_blob_service_container"}},
		{"azure_azurestackhci", azureGroup + "Microsoft.AzureStackHCI/clusters/{a}", []string{"azure_stack_hci_cluster", "azure_stack_hci_resource_group_cluster"}},
		{"azure_nginx", azureGroup + "Nginx.NginxPlus/nginxDeployments/{a}", []string{"azure_nginx_deployment", "azure_nginx_resource_group_nginx_deployment"}},
		{"azure_resources_locks", "/{scope}/providers/Microsoft.Authorization/locks/{lockName}", []string{"azure_authorization_lock", "azure_authorization_scope_lock"}},
		{"azure_resources_openapi", "/providers/Microsoft.Management/managementGroups/{g}/providers/Microsoft.Authorization/policyDefinitions/{d}", []string{"azure_authorization_policy_definition", "azure_authorization_management_group_policy_definition"}},
		{"azure_compute", azureGroup + "Microsoft.Compute/images/{a}", []string{"azure_compute_image", "azure_compute_resource_group_image"}},
	} {
		if got := Names(c.provider, Address(c.path)); !slices.Equal(got, c.want) {
			t.Errorf("%s is %v, want %v", c.path, got, c.want)
		}
	}
}

const azureGroup = "/subscriptions/{subscriptionId}/resourceGroups/{resourceGroupName}/providers/"

func TestAddress(t *testing.T) {
	for path, want := range map[string]string{
		"/repos/{owner}/{repo}/keys/{key_id}": "/repos/{}/{}/keys/{}",
		"/things/":                            "/things",
		"/{linkId}":                           "/{linkId}",
	} {
		if got := Address(path); got != want {
			t.Errorf("%s is at %s, want %s", path, got, want)
		}
	}
}

// Only a version that is stable can have the short name. So a beta never keeps
// the name from the version that comes after it.
func TestKindNames(t *testing.T) {
	for _, c := range []struct {
		group, version, kind string
		want                 []string
	}{
		{"", "v1", "ConfigMap", []string{"kubernetes_core_config_map", "kubernetes_core_v1_config_map"}},
		{"apps", "v1", "Deployment", []string{"kubernetes_apps_deployment", "kubernetes_apps_v1_deployment"}},
		{"storage.k8s.io", "v1", "CSIDriver", []string{"kubernetes_storage_csi_driver", "kubernetes_storage_v1_csi_driver"}},
		{"storage.k8s.io", "v1", "StorageClass", []string{"kubernetes_storage_class", "kubernetes_storage_v1_storage_class"}},
		{"networking.k8s.io", "v1", "IPAddress", []string{"kubernetes_networking_ip_address", "kubernetes_networking_v1_ip_address"}},
		{"scheduling.k8s.io", "v1beta1", "PodGroup", []string{"kubernetes_scheduling_v1beta1_pod_group"}},
	} {
		if got := KindNames("kubernetes", c.group, c.version, c.kind); !slices.Equal(got, c.want) {
			t.Errorf("%s/%s %s is %v, want %v", c.group, c.version, c.kind, got, c.want)
		}
	}
}

var own = []string{"azure", "cloudflare", "datadog", "digitalocean", "github", "kubernetes"}

// The files can be read, nothing in them is there twice, and a name that isn't
// the shortest one of the rule says why. No name has a word in it that is only
// about how an API answers.
func TestTheFilesOfNames(t *testing.T) {
	for _, provider := range own {
		f := FixedNames(provider)
		if len(f.Lines) == 0 {
			t.Errorf("%s has no names", provider)
		}
		for _, l := range f.Lines {
			short := l.Name
			if provider != "kubernetes" {
				short = Names(provider, l.Address)[0]
			}
			if _, ok := Reasons[l.Why]; l.Why != "" && !ok {
				t.Errorf("%s: %q isn't one of the Reasons", l.Name, l.Why)
			}
			if l.Why != Same && l.Why != Gone && provider != "kubernetes" && (l.Name != short) != (l.Why != "") {
				t.Errorf("%s at %s: the rule says %s, and the reason is %q", l.Name, l.Address, short, l.Why)
			}
			for w := range strings.SplitSeq(l.Name, "_") {
				if slices.Contains([]string{"response", "result", "envelope", "contract", "openapi"}, w) && !strings.Contains(strings.ToLower(l.Address), w) {
					t.Errorf("%s has %q in it, and its address %s doesn't", l.Name, w, l.Address)
				}
			}
			if !strings.HasPrefix(l.Name, provider+"_") {
				t.Errorf("%s isn't a name of %s", l.Name, provider)
			}
		}
	}
}

func TestParseFixed(t *testing.T) {
	for text, want := range map[string]string{
		"one_a\t/a/{}\none_a\t/b/{}\n": "one_a is the name of /a/{} and of /b/{}",
		"one_a\t/a/{}\none_b\t/A/{}\n": "/A/{} has two names, one_a and one_b",
		"one_a\t/a/{}\tsame\n":         "/a/{} is to be the same as one_a, which has no address of its own",
		"one_a\n":                      "isn't a name, an address and a reason",
	} {
		if _, err := ParseFixed(text); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, want %q", text, err, want)
		}
	}
}

// A type that comes later gets the longer name, also when it would be the first
// one in the document, and what can't have a name of its own is an error.
func TestChoose(t *testing.T) {
	f, err := ParseFixed("one_thing\t/zones/{}/things/{}\n")
	if err != nil {
		t.Fatal(err)
	}
	taken := map[string]string{}
	for _, c := range []struct {
		address, want string
	}{
		{"/accounts/{}/things/{}", "one_account_thing"},
		{"/zones/{}/things/{}", "one_thing"},
		{"/accounts/{}/others/{}", "one_other"},
		{"/v1/accounts/{}/things/{}", "one_v1_thing"},
	} {
		if got, err := f.Choose(c.address, Names("one", c.address), taken); err != nil || got != c.want {
			t.Errorf("%s is called %q, want %q (%v)", c.address, got, c.want, err)
		}
	}
	if name, err := f.Choose("/things/{}", Names("one", "/things/{}"), taken); err == nil {
		t.Errorf("/things/{} is called %s, and /zones/{}/things/{} has that name", name)
	}
}
