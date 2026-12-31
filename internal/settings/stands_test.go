package settings

import "testing"

func TestStandsFor(t *testing.T) {
	for _, c := range []struct{ provider, path, param, setting string }{
		{"azure", "/subscriptions/{subscriptionId}/resourceGroups/{name}", "subscriptionId", "subscription_id"},
		{"azure", "/Subscriptions/{id}/providers/a/{b}", "id", "subscription_id"},
		{"azure", "/subscriptions/{subscriptionId}", "", ""}, // the subscription itself
		{"azure", "/{scope}/providers/a/{b}", "", ""},
		{"azure", "/providers/Microsoft.Management/managementGroups/{id}/subscriptions/{subscriptionId}", "", ""},
		{"google", "/projects/{project}/zones/{zone}/disks/{disk}", "project", "project"},
		{"google", "/v1/projects/{project}/topics/{topic}", "project", "project"},
		{"google", "/v1/projects/{project}:setIamPolicy", "project", "project"},
		{"google", "/bigquery/v2/projects/{project_id}/datasets/{dataset}", "project_id", "project"},
		{"google", "/v3/projects/{project}", "", ""},
		{"google", "/v1/{v1_id}/{v1_id2}/feeds/{feed}", "", ""}, // or a folder, or an organization
		{"google", "/v1/organizations/{organization}/projects/{project}/a/{b}", "", ""},
		{"cloudflare", "/accounts/{account_id}/r2/buckets/{bucket}", "account_id", "account_id"},
		{"cloudflare", "/accounts/{account_id}", "", ""},
		{"cloudflare", "/zones/{zone_id}/dns_records/{id}", "", ""},
		{"github", "/repos/{owner}/{repo}", "owner", "owner"},
		{"github", "/orgs/{org}/hooks/{hook_id}", "org", "owner"},
		{"github", "/scim/v2/organizations/{org}/Users/{id}", "org", "owner"},
		{"github", "/enterprises/{enterprise}/rulesets/{id}", "", ""},
		{"kubernetes", "/api/v1/namespaces/{namespace}/secrets/{name}", "namespace", "namespace"},
		{"kubernetes", "/apis/apps/v1/namespaces/{namespace}/deployments/{name}", "namespace", "namespace"},
		{"kubernetes", "/api/v1/namespaces/{name}", "", ""},
		{"datadog", "/api/v1/monitor/{id}", "", ""},
	} {
		if param, setting := StandsFor(c.provider, c.path); param != c.param || setting != c.setting {
			t.Errorf("%s %s: %q stands for %q, want %q and %q", c.provider, c.path, param, setting, c.param, c.setting)
		}
	}
}
