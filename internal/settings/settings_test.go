package settings

import (
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// config is what a stack says, as ubx sends it: every setting, and nil for one that
// it doesn't say.
func config(t *testing.T, provider string, said map[string]any) *tfprotov6.DynamicValue {
	t.Helper()
	typ := Schema(provider).ValueType()
	all := map[string]tftypes.Value{}
	for _, s := range Of(provider) {
		all[s.Name] = tftypes.NewValue(tftypes.String, said[s.Name])
	}
	for name := range said {
		if _, ok := all[name]; !ok {
			t.Fatalf("%s has no setting %s", provider, name)
		}
	}
	out, err := tfprotov6.NewDynamicValue(typ, tftypes.NewValue(typ, all))
	if err != nil {
		t.Fatal(err)
	}
	return &out
}

// The table of ADR 0025. A name with a ! has to be said, and one with a = stays.
func TestSettingsAreTheOnesOfTheDecision(t *testing.T) {
	want := map[string]string{
		"aws": "region! account_id=", "azure": "subscription_id! tenant_id=", "google": "project!",
		"cloudflare": "account_id!", "github": "owner! server=", "kubernetes": "server!= namespace",
		"datadog": "site=", "digitalocean": "team_uuid=",
	}
	if len(Providers()) != len(want) {
		t.Errorf("these have settings: %v", Providers())
	}
	for provider, w := range want {
		var got []string
		for _, s := range Of(provider) {
			name := s.Name
			if s.Required {
				name += "!"
			}
			if s.Stays {
				name += "="
			}
			got = append(got, name)
			// Where a person finds the value is a program or a page.
			if !strings.Contains(s.Description, "`") && !strings.Contains(s.Description, "address of") || !strings.HasSuffix(s.Description, ".") {
				t.Errorf("%s: %s doesn't say where a person finds it: %s", provider, s.Name, s.Description)
			}
		}
		if strings.Join(got, " ") != w {
			t.Errorf("%s has %v, and the decision %s", provider, got, w)
		}
	}
}

func TestTake(t *testing.T) {
	const id = "0a1b2c3d-0000-4000-8000-000000000001"
	tests := []struct {
		provider, name, says string
		want                 string // or "" if it is refused
	}{
		{"aws", "region", "eu-central-1", "eu-central-1"},
		{"aws", "region", "us-gov-west-1", "us-gov-west-1"},
		{"aws", "region", "cn-northwest-1", "cn-northwest-1"},
		{"aws", "region", "eusc-de-east-1", "eusc-de-east-1"},
		{"aws", "region", "eu-central", ""},
		{"aws", "region", "Frankfurt", ""},
		{"aws", "region", "eu-central-1a", ""},
		{"aws", "region", "eu-central-1.evil.com/", ""},
		{"aws", "region", "eu-central-1\n", ""},
		{"aws", "region", "us-iso-east-1", ""},
		{"aws", "account_id", "123456789012", "123456789012"},
		{"aws", "account_id", "1234", ""},
		{"azure", "subscription_id", id, id},
		{"azure", "subscription_id", "/subscriptions/" + id, ""},
		{"azure", "tenant_id", "example.com", ""},
		{"google", "project", "my-project", "my-project"},
		{"google", "project", "projects/my-project", "my-project"},
		{"google", "project", "example.com:my-project", "example.com:my-project"},
		{"google", "project", "123456789", "123456789"},
		{"google", "project", "projects/a/b", ""},
		{"google", "project", "My Project", ""},
		{"cloudflare", "account_id", "0123456789abcdef0123456789abcdef", "0123456789abcdef0123456789abcdef"},
		{"cloudflare", "account_id", "my-account", ""},
		{"github", "owner", "my-org", "my-org"},
		{"github", "owner", "my-org/repo", ""},
		{"github", "server", "github.example.com", "https://github.example.com"},
		{"github", "server", "https://GitHub.example.com/", "https://github.example.com"},
		{"github", "server", "http://github.example.com", ""},
		{"github", "server", "https://github.example.com/api/v3", ""},
		{"kubernetes", "server", "https://10.0.0.1:6443", "https://10.0.0.1:6443"},
		{"kubernetes", "server", "https://[::1]:6443", "https://[::1]:6443"},
		{"kubernetes", "server", "https://rancher.example.com/k8s/clusters/c-1/", "https://rancher.example.com/k8s/clusters/c-1"},
		{"kubernetes", "server", "http://127.0.0.1:8001", "http://127.0.0.1:8001"},
		{"kubernetes", "server", "http://10.0.0.1:8080", ""},
		{"kubernetes", "server", "10.0.0.1:6443", ""},
		{"kubernetes", "server", "https://a.example.com/?x=1", ""},
		{"kubernetes", "server", "https://a.example.com/{server}", ""},
		{"kubernetes", "server", "https://a.example.com:port", ""},
		{"kubernetes", "server", "https:///path", ""},
		{"kubernetes", "namespace", "default", "default"},
		{"kubernetes", "namespace", "a/b", ""},
		{"datadog", "site", "us5.datadoghq.com", "us5.datadoghq.com"},
		{"datadog", "site", "datadoghq.eu", "datadoghq.eu"},
		{"datadog", "site", "datadoghq.co", ""},
		{"datadog", "site", "https://datadoghq.com", ""},
		{"digitalocean", "team_uuid", "4e1bfbc3-dc3e-41f2-a18f-1b4d7ba71679", "4e1bfbc3-dc3e-41f2-a18f-1b4d7ba71679"},
		{"digitalocean", "team_uuid", "5df3e3004a17e242b7c20ca6c9fc25b701a47ece", "5df3e3004a17e242b7c20ca6c9fc25b701a47ece"},
		{"digitalocean", "team_uuid", "my team", ""},
	}
	good := map[string]string{"region": "us-east-1", "subscription_id": id, "project": "p1", "account_id": "0123456789abcdef0123456789abcdef", "owner": "o", "server": "https://k.example.com"}
	for _, tt := range tests {
		said := map[string]any{}
		for _, s := range Of(tt.provider) {
			if s.Required {
				said[s.Name] = good[s.Name]
			}
		}
		said[tt.name] = tt.says
		v, err := Take(tt.provider, config(t, tt.provider, said))
		if tt.want == "" {
			if err == nil {
				t.Errorf("%s: %s = %q was taken", tt.provider, tt.name, tt.says)
			} else if text := err.Error(); !strings.Contains(text, "the setting "+tt.name) || !strings.Contains(text, description(tt.provider, tt.name)) {
				t.Errorf("%s: %s = %q: the refusal doesn't help: %s", tt.provider, tt.name, tt.says, text)
			}
			continue
		}
		if err != nil || v.Get(tt.name) != tt.want {
			t.Errorf("%s: %s = %q became %q, %v", tt.provider, tt.name, tt.says, v.Get(tt.name), err)
		}
	}
}

func description(provider, name string) string {
	of := Of(provider)
	return of[slices.IndexFunc(of, func(s Setting) bool { return s.Name == name })].Description
}

// A login in an address isn't repeated in the refusal.
func TestTakeKeepsALoginToItself(t *testing.T) {
	for _, server := range []string{"https://me:made-up-secret@k.example.com", "https://me:made-up-secret@k.example.com:x"} {
		_, err := Take("kubernetes", config(t, "kubernetes", map[string]any{"server": server}))
		if err == nil || strings.Contains(err.Error(), "made-up-secret") {
			t.Errorf("%v", err)
		}
	}
}

func TestTakeNamesWhatIsMissing(t *testing.T) {
	for _, provider := range Providers() {
		_, err := Take(provider, config(t, provider, nil))
		for _, s := range Of(provider) {
			if said := err != nil && strings.Contains(err.Error(), "the setting "+s.Name+" is missing. "+s.Description); said != s.Required {
				t.Errorf("%s without %s: %v", provider, s.Name, err)
			}
		}
		if _, err := Take(provider, nil); (err == nil) != (len(Of(provider)) == 0 || !slices.ContainsFunc(Of(provider), func(s Setting) bool { return s.Required })) {
			t.Errorf("%s without a config: %v", provider, err)
		}
	}
	if _, err := Take("somebody", nil); err != nil {
		t.Errorf("a provider without settings: %v", err)
	}
	unknown := map[string]any{"region": tftypes.UnknownValue}
	if _, err := Take("aws", config(t, "aws", unknown)); err == nil || !strings.Contains(err.Error(), "isn't known yet") {
		t.Errorf("a region that isn't known: %v", err)
	}
}
