package snapshot

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ubiquex/ubx-provider-dynamic/internal/config"
)

// The logins and the addresses are the ones of the published snapshots.
func TestNeedsAreOfTheLoginsAndTheAddresses(t *testing.T) {
	header := func(names ...string) config.Auth {
		var all []map[string]any
		for _, n := range names {
			all = append(all, map[string]any{"name": "X-Key", "value_env": n})
		}
		return config.Auth{Type: "api_key_header", Params: map[string]any{"headers": all}}
	}
	for name, c := range map[string]struct {
		members map[string]config.Auth // address -> login
		want    string
	}{
		"kubernetes":   {map[string]config.Auth{"{server}": {}}, `{"environment":[],"talks_to":[],"stays":["server"]}`},
		"github":       {map[string]config.Auth{"{server}": header("GITHUB_TOKEN")}, `{"environment":["GITHUB_TOKEN"],"talks_to":["api.github.com"],"stays":["server"]}`},
		"cloudflare":   {map[string]config.Auth{"https://api.cloudflare.com/client/v4": {}}, `{"environment":[],"talks_to":["api.cloudflare.com"],"stays":[]}`},
		"digitalocean": {map[string]config.Auth{"https://api.digitalocean.com": {}}, `{"environment":[],"talks_to":["api.digitalocean.com"],"stays":["team_uuid"]}`},
		"datadog": {map[string]config.Auth{"https://api.{site}": header("DATADOG_API_KEY", "DATADOG_APP_KEY")},
			`{"environment":["DATADOG_API_KEY","DATADOG_APP_KEY"],"talks_to":["api.ap1.datadoghq.com","api.ap2.datadoghq.com","api.datadoghq.com","api.datadoghq.eu","api.ddog-gov.com","api.uk1.datadoghq.com","api.us2.ddog-gov.com","api.us3.datadoghq.com","api.us5.datadoghq.com"],"stays":["site"]}`},
		"google": {map[string]config.Auth{"https://compute.googleapis.com/compute/v1": {}, "https://iam.googleapis.com": {}},
			`{"environment":[],"talks_to":["*.googleapis.com"],"stays":[]}`},
		"azure": {map[string]config.Auth{"https://management.azure.com": {Type: "oauth2_client_credentials", Params: map[string]any{
			"token_url": "https://login.microsoftonline.com/x/token", "client_id_env": "AZURE_CLIENT_ID", "client_secret_env": "AZURE_CLIENT_SECRET"}}},
			`{"environment":["AZURE_CLIENT_ID","AZURE_CLIENT_SECRET"],"talks_to":["login.microsoftonline.com","management.azure.com"],"stays":["tenant_id"]}`},
		"aws": {map[string]config.Auth{
			"https://aws.example.invalid":               {},
			"https://cloudcontrolapi.{region}.{domain}": {Type: "aws_sigv4", Params: map[string]any{"region": "us-east-1", "service": "cloudcontrolapi", "credential_source": "env"}}},
			`{"environment":["AWS_ACCESS_KEY_ID","AWS_SECRET_ACCESS_KEY","AWS_SESSION_TOKEN"],"talks_to":["*.amazonaws.com","*.amazonaws.com.cn","*.amazonaws.eu"],"stays":["account_id"]}`},
	} {
		members := map[string]*MemberSnapshot{}
		for at, login := range c.members {
			members[at] = &MemberSnapshot{BaseURL: at, Auth: login}
		}
		n, err := needsOf(name, members)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if got, _ := json.Marshal(n); string(got) != c.want {
			t.Errorf("%s needs\n%s\nwant\n%s", name, got, c.want)
		}
	}
}

// With a profile the SDK of AWS looks for the login, and in more places.
func TestNeedsOfAProfileOfAWS(t *testing.T) {
	n, err := needsOf("aws", map[string]*MemberSnapshot{"aws": {BaseURL: "https://cloudcontrolapi.{region}.{domain}",
		Auth: config.Auth{Type: "aws_sigv4", Params: map[string]any{"region": "us-east-1", "service": "cloudcontrolapi", "credential_source": "profile"}}}})
	if err != nil {
		t.Fatal(err)
	}
	all := " " + strings.Join(n.Environment, " ") + " " + strings.Join(n.TalksTo, " ") + " "
	for _, want := range []string{"AWS_PROFILE", "AWS_CONFIG_FILE", "AWS_ROLE_ARN", "AWS_CONTAINER_CREDENTIALS_FULL_URI", "*.amazonaws.com", "*.signin.aws.amazon.com"} {
		if !strings.Contains(all, " "+want+" ") {
			t.Errorf("%s isn't in%s", want, all)
		}
	}
	// With this one the requests with the login would go somewhere else.
	if strings.Contains(all, "ENDPOINT_URL") {
		t.Errorf("a variable that names another address is in%s", all)
	}
}

func TestNeedsAreInTheManifestAndMakeAVersion(t *testing.T) {
	members := func() map[string]*MemberSnapshot {
		return map[string]*MemberSnapshot{"aws": cfnMember(t, identityQueueSchema)}
	}
	made := func(prev *Snapshot) *Snapshot {
		m := members()
		m["aws"].BaseURL = "https://cloudcontrolapi.{region}.{domain}"
		snap, err := AssembleGroup("aws", prev, m, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		return snap
	}
	first, dir := made(nil), t.TempDir()
	if err := SaveSplit(dir, first); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Needs struct{ Environment, TalksTo, Stays []string }
	}
	if err := json.Unmarshal(raw, &manifest); err != nil || manifest.Needs.Environment == nil || len(manifest.Needs.Stays) != 1 {
		t.Errorf("the manifest is %s", raw)
	}
	back, err := LoadSplit(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !back.Needs.Equal(first.Needs) {
		t.Errorf("%+v came back as %+v", first.Needs, back.Needs)
	}
	if next := made(back); next.Version != first.Version {
		t.Errorf("nothing changed, and %s became %s", first.Version, next.Version)
	}
	back.Needs = nil // as one from before
	if next := made(back); next.Version != "1.0.1" {
		t.Errorf("a snapshot without needs has %s and became %s", first.Version, next.Version)
	}
}

func TestNoNeedsWithoutAnAddress(t *testing.T) {
	for _, at := range []string{"", "https://api.{who}", "nowhere"} {
		if n, err := needsOf("datadog", map[string]*MemberSnapshot{"one": {BaseURL: at}}); err == nil {
			t.Errorf("%q has %+v", at, n)
		}
	}
}
