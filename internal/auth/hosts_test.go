package auth

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ubiquex/ubx-provider-dynamic/internal/hosts"
	"github.com/ubiquex/ubx-provider-dynamic/internal/restexec"
	"github.com/ubiquex/ubx-provider-dynamic/internal/settings"
)

func declared(t *testing.T, all ...string) *hosts.Allowed {
	t.Helper()
	may, err := hosts.Allow(all)
	if err != nil {
		t.Fatal(err)
	}
	return may
}

// The secret goes to the token_url, so that has to be a host of the manifest, and
// no answer can send it on.
func TestOAuth2AsksOnlyADeclaredHost(t *testing.T) {
	var asked, on atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { on.Add(1) }))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	t.Setenv("UBX_TEST_ID", "made-up")
	t.Setenv("UBX_TEST_SECRET", "made-up-secret")
	for host, want := range map[string]struct {
		says  string
		asked int32
	}{"login.example.com": {"doesn't declare", 0}, "localhost": {"307", 2}} { // the library tries both ways to send the secret
		a, err := Build("oauth2_client_credentials", map[string]any{"token_url": srv.URL, "client_id_env": "UBX_TEST_ID", "client_secret_env": "UBX_TEST_SECRET"})
		if err != nil {
			t.Fatal(err)
		}
		asked.Store(0)
		req, _ := http.NewRequest("GET", "https://api.example.com", nil)
		err = a.(restexec.Placed).For(settings.Values{}, declared(t, host)).Apply(req)
		if err == nil || !strings.Contains(err.Error(), want.says) || strings.Contains(err.Error(), "made-up-secret") {
			t.Errorf("%s: %v", host, err)
		}
		if asked.Load() != want.asked || on.Load() != 0 {
			t.Errorf("%s: asked %d times, and %d times where it was sent on", host, asked.Load(), on.Load())
		}
	}
}

// A variable can say where STS is. The keys of a profile don't go there if the
// manifest doesn't declare it. The address can't exist (RFC 2606), so that nothing
// leaves this test if the check is broken.
func TestTheLoginOfAWSAsksOnlyADeclaredHost(t *testing.T) {
	for _, name := range os.Environ() {
		if name, _, _ := strings.Cut(name, "="); strings.HasPrefix(name, "AWS_") {
			t.Setenv(name, "")
			os.Unsetenv(name)
		}
	}
	dir := t.TempDir()
	profile := filepath.Join(dir, "config")
	if err := os.WriteFile(profile, []byte(`[default]
role_arn = arn:aws:iam::123456789012:role/made-up
source_profile = keys
[profile keys]
aws_access_key_id = AKIAMADEUP
aws_secret_access_key = made-up-secret
`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AWS_CONFIG_FILE", profile)
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(dir, "none"))
	t.Setenv("AWS_ENDPOINT_URL_STS", "https://sts.example.invalid")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	t.Setenv("AWS_MAX_ATTEMPTS", "1")
	a, err := Build("aws_sigv4", map[string]any{"region": "us-east-1", "service": "cloudcontrolapi", "credential_source": "profile"})
	if err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest("POST", "https://cloudcontrolapi.us-east-1.amazonaws.com/", nil)
	err = a.(restexec.Placed).For(settings.Values{}, declared(t, awsLogins...)).Apply(req)
	if err == nil || !strings.Contains(err.Error(), "sts.example.invalid is a host that this provider doesn't declare") || strings.Contains(err.Error(), "made-up-secret") {
		t.Errorf("got %v", err)
	}
}
