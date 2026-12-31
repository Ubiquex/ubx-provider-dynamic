package auth

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ubiquex/ubx-provider-dynamic/internal/hosts"
	"github.com/ubiquex/ubx-provider-dynamic/internal/offline"
	"github.com/ubiquex/ubx-provider-dynamic/internal/restexec"
	"github.com/ubiquex/ubx-provider-dynamic/internal/settings"
)

// Every test here has a login in it, and none of them reaches anything outside.
func TestMain(m *testing.M) { offline.Main(m) }

// world is where a test looks for a login: a home, programs, and stand-ins at the
// real addresses, which write down what they are asked.
type world struct {
	*testing.T
	home string
	fail string // "" or how every stand-in fails, see TestNothingOfALogin and TestNoAnswer

	mu   sync.Mutex
	got  []*http.Request
	sent []string // the bodies
}

func newWorld(t *testing.T) *world {
	t.Helper()
	offline.Need(t)
	w := &world{T: t, home: t.TempDir()}
	t.Setenv("HOME", w.home)
	t.Setenv("PATH", filepath.Join(w.home, "bin")+":/usr/bin:/bin")
	// The SDK of AWS looks for the home once, when the program starts.
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(w.home, ".aws", "config"))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(w.home, ".aws", "credentials"))
	return w
}

// nowhere is that this isn't a machine of a cloud.
func (w *world) nowhere() {
	offline.Serve(w.T, imds, http.NotFoundHandler())
}

func (w *world) file(name, text string) string {
	w.Helper()
	path := filepath.Join(w.home, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		w.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o700); err != nil {
		w.Fatal(err)
	}
	return path
}

func (w *world) env(all map[string]string) {
	for name, v := range all {
		w.Setenv(name, v)
	}
}

// anID is one that no other test has. The library keeps the token of a machine's
// identity for as long as the program runs.
func (w *world) anID() string {
	id := fmt.Sprint(time.Now().UnixNano())
	w.Setenv("AZURE_CLIENT_ID", id)
	return id
}

// program is one in the PATH.
func (w *world) program(name, script string) {
	switch w.fail {
	case "refuses":
		script = "echo hush-in-an-answer; echo hush-in-an-error >&2; exit 1"
	case "nonsense":
		script = "echo hush-in-an-answer; echo '{\"a\": \"hush-in-json'; echo hush-in-an-error >&2"
	}
	w.file("bin/"+name, "#!/bin/sh\n"+script)
}

func (w *world) answers(at string, answer func(req *http.Request, body string) (int, string)) {
	w.Helper()
	offline.Serve(w.T, at, http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		raw, _ := io.ReadAll(req.Body)
		w.mu.Lock()
		w.got, w.sent = append(w.got, req), append(w.sent, string(raw))
		w.mu.Unlock()
		if strings.HasPrefix(req.URL.Path, "/computeMetadata") {
			rw.Header().Set("Metadata-Flavor", "Google")
		}
		if w.fail == "closes" {
			if c, _, err := rw.(http.Hijacker).Hijack(); err == nil {
				c.Close()
			}
			return
		}
		if w.fail != "" {
			w.echo(rw, req, string(raw))
			return
		}
		status, text := answer(req, string(raw))
		if strings.HasPrefix(text, "{") {
			rw.Header().Set("Content-Type", "application/json")
		}
		rw.WriteHeader(status)
		io.WriteString(rw, text)
	}))
}

// gives is a stand-in that gives a token for a request that has all of these in it.
func (w *world) gives(at, token string, has ...string) {
	w.answers(at, func(req *http.Request, body string) (int, string) {
		if strings.HasSuffix(req.URL.Path, "/.well-known/openid-configuration") {
			tenant := strings.Split(req.URL.Path, "/")[1]
			return 200, fmt.Sprintf(`{"token_endpoint": "https://%s/%[2]s/oauth2/v2.0/token", "authorization_endpoint": "https://%[1]s/%[2]s/oauth2/v2.0/authorize", "issuer": "https://%[1]s/%[2]s/v2.0"}`, req.Host, tenant)
		}
		all := req.Method + " " + req.URL.String() + "\n" + body + "\n"
		for name, v := range req.Header {
			all += name + ": " + strings.Join(v, ", ") + "\n"
		}
		if q, err := url.QueryUnescape(body); err == nil {
			all += q
		}
		for _, one := range has {
			if !strings.Contains(all, one) {
				w.Errorf("a login is asked for without %q:\n%s", one, all)
				return 400, `{"error": "invalid_request"}`
			}
		}
		return 200, fmt.Sprintf(`{"access_token": %q, "token_type": "Bearer", "expires_in": 3600, "expires_on": "%d", "resource": "https://management.azure.com/"}`, token, time.Now().Add(time.Hour).Unix())
	})
}

func valuesOf(t *testing.T, provider string, said map[string]string) settings.Values {
	t.Helper()
	v := settings.New(provider).Values()
	for name, value := range said {
		var err error
		if v, err = v.With(name, value); err != nil {
			t.Fatal(err)
		}
	}
	return v
}

// may are the hosts of a provider, as its manifest has them.
func mayOf(t *testing.T, provider string, v settings.Values, more ...string) *hosts.Allowed {
	t.Helper()
	n, err := NeedsOf(provider, map[string]any{"service": "made-up"})
	if err != nil {
		t.Fatal(err)
	}
	may, err := declared(t, append(n.Hosts, more...)...).With(v.Named()...)
	if err != nil {
		t.Fatal(err)
	}
	return may
}

// apply is a request with the login of a provider on it.
func (w *world) apply(provider, at string, said map[string]string) (*http.Request, error) {
	w.Helper()
	built, err := Build(provider, map[string]any{"service": "cloudcontrolapi"})
	if err != nil {
		w.Fatal(err)
	}
	u, err := url.Parse(at)
	if err != nil {
		w.Fatal(err)
	}
	v := valuesOf(w.T, provider, said)
	var more []string
	if !hosts.Local(u.Hostname()) && u.Port() == "" {
		more = []string{u.Hostname()}
	}
	req, err := http.NewRequestWithContext(context.Background(), "GET", at, nil)
	if err != nil {
		w.Fatal(err)
	}
	err = built.(restexec.Placed).For(v, mayOf(w.T, provider, v, more...)).Apply(req)
	return req, err
}

func aKey(t *testing.T) (certificate, key string) {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	c := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "made up"}, NotAfter: time.Now().Add(time.Hour)}
	raw, err := x509.CreateCertificate(rand.Reader, c, c, &k.PublicKey, k)
	if err != nil {
		t.Fatal(err)
	}
	pkcs8, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: raw})), string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8}))
}

const (
	arm    = "https://management.azure.com/subscriptions"
	pubsub = "https://pubsub.googleapis.com/v1/projects/a/topics"
	tenant = "11111111-1111-1111-1111-111111111111"
	entra  = "login.microsoftonline.com"
	imds   = "http://169.254.169.254"
)

// way is one way to log in: where the login is, and what a request has then.
type way struct {
	provider, at string
	said         map[string]string
	prepare      func(*world)
	header, has  string
	// also is another header, and asked how many requests the login needed.
	also  map[string]string
	asked int
}

func cli(token string) string {
	return fmt.Sprintf("[ \"$1 $2\" = 'account get-access-token' ] || exit 2\necho '{\"accessToken\": \"%s\", \"expires_on\": %d}'\n", token, time.Now().Add(time.Hour).Unix())
}

func serviceAccountFile(w *world, more string) string {
	_, key := aKey(w.T)
	raw, _ := json.Marshal(key)
	return fmt.Sprintf(`{"type": "service_account", "client_email": "made-up@example.iam.gserviceaccount.com", "private_key_id": "1", "private_key": %s, "token_uri": "https://accounts.google.com/o/oauth2/token"%s}`, raw, more)
}

const aPerson = `{"type": "authorized_user", "client_id": "made-up-id", "client_secret": "hush-secret", "refresh_token": "hush-refresh", "quota_project_id": "of-the-file"}`

var ways = map[string]way{
	"azure: a secret": {provider: "azure", at: arm, asked: 2, has: "Bearer hush-from-a-secret", prepare: func(w *world) {
		w.env(map[string]string{"AZURE_TENANT_ID": tenant, "AZURE_CLIENT_ID": "made-up-id", "AZURE_CLIENT_SECRET": "hush-secret"})
		w.gives(entra, "hush-from-a-secret", "/"+tenant+"/oauth2/v2.0/token", "hush-secret", "https://management.azure.com/.default")
	}},
	"azure: the tenant of the settings": {provider: "azure", at: arm, asked: 2, said: map[string]string{"tenant_id": tenant}, has: "Bearer " + tokenOf(tenant), prepare: func(w *world) {
		w.env(map[string]string{"AZURE_CLIENT_ID": "made-up-id", "AZURE_CLIENT_SECRET": "hush-secret"})
		w.gives(entra, tokenOf(tenant), "/"+tenant+"/oauth2/v2.0/token")
	}},
	"azure: a certificate": {provider: "azure", at: arm, asked: 2, has: "Bearer hush-from-a-certificate", prepare: func(w *world) {
		cert, key := aKey(w.T)
		w.env(map[string]string{"AZURE_TENANT_ID": tenant, "AZURE_CLIENT_ID": "made-up-id", "AZURE_CLIENT_CERTIFICATE_PATH": w.file("cert.pem", cert+key)})
		w.gives(entra, "hush-from-a-certificate", "client_assertion=")
	}},
	"azure: workload identity": {provider: "azure", at: arm, asked: 2, has: "Bearer hush-from-a-federation", prepare: func(w *world) {
		w.env(map[string]string{"AZURE_TENANT_ID": tenant, "AZURE_CLIENT_ID": "made-up-id", "AZURE_FEDERATED_TOKEN_FILE": w.file("token", "hush-token-of-the-cluster")})
		w.gives(entra, "hush-from-a-federation", "client_assertion=hush-token-of-the-cluster")
	}},
	"azure: managed identity": {provider: "azure", at: arm, asked: 1, has: "Bearer hush-from-the-machine", prepare: func(w *world) {
		w.gives(imds, "hush-from-the-machine", "client_id="+w.anID(), "/metadata/identity/oauth2/token", "Metadata: true", "management.azure.com")
	}},
	"azure: a managed identity of App Service": {provider: "azure", at: arm, asked: 1, has: "Bearer hush-from-the-app", prepare: func(w *world) {
		w.env(map[string]string{"IDENTITY_ENDPOINT": "http://169.254.131.2/msi/token", "IDENTITY_HEADER": "hush-header"})
		w.gives("http://169.254.131.2", "hush-from-the-app", "client_id="+w.anID(), "X-Identity-Header: hush-header")
	}},
	"azure: az": {provider: "azure", at: arm, has: "Bearer hush-from-az", prepare: func(w *world) {
		w.nowhere()
		w.program("az", cli("hush-from-az"))
	}},
	"azure: az in a machine without an identity": {provider: "azure", at: arm, asked: 1, has: "Bearer hush-from-az", prepare: func(w *world) {
		w.anID()
		w.answers(imds, func(*http.Request, string) (int, string) {
			return 400, `{"error": "invalid_request", "error_description": "Identity not found"}`
		})
		w.program("az", cli("hush-from-az"))
	}},

	"google: the key of a service account": {provider: "google", at: pubsub, asked: 1, said: map[string]string{"project": "mine"}, has: "Bearer hush-from-a-key", also: map[string]string{"X-Goog-User-Project": ""}, prepare: func(w *world) {
		w.env(map[string]string{"GOOGLE_APPLICATION_CREDENTIALS": w.file("key.json", serviceAccountFile(w, ""))})
		w.gives("oauth2.googleapis.com", "hush-from-a-key", "assertion=")
	}},
	"google: the file of gcloud": {provider: "google", at: pubsub, asked: 1, said: map[string]string{"project": "mine"}, has: "Bearer hush-from-a-person", also: map[string]string{"X-Goog-User-Project": "mine"}, prepare: func(w *world) {
		w.file(".config/gcloud/application_default_credentials.json", aPerson)
		w.gives("oauth2.googleapis.com", "hush-from-a-person", "hush-refresh")
	}},
	"google: the file of gcloud elsewhere": {provider: "google", at: pubsub, asked: 1, has: "Bearer hush-from-a-person", also: map[string]string{"X-Goog-User-Project": "of-the-file"}, prepare: func(w *world) {
		w.env(map[string]string{"CLOUDSDK_CONFIG": filepath.Dir(w.file("other/application_default_credentials.json", aPerson))})
		w.gives("oauth2.googleapis.com", "hush-from-a-person", "hush-refresh")
	}},
	"google: the metadata server": {provider: "google", at: pubsub, asked: 1, said: map[string]string{"project": "mine"}, has: "Bearer hush-from-the-machine", also: map[string]string{"X-Goog-User-Project": ""}, prepare: func(w *world) {
		w.gives(imds, "hush-from-the-machine", "/computeMetadata/v1/instance/service-accounts/default/token", "Metadata-Flavor: Google", "cloud-platform")
	}},
	"google: federation with a file": {provider: "google", at: pubsub, asked: 2, has: "Bearer hush-from-the-account", prepare: func(w *world) {
		token := w.file("token", "hush-token-of-a-ci")
		w.env(map[string]string{"GOOGLE_APPLICATION_CREDENTIALS": w.file("federation.json", fmt.Sprintf(`{"type": "external_account", "audience": "//iam.googleapis.com/projects/1/locations/global/workloadIdentityPools/a/providers/b",
			"subject_token_type": "urn:ietf:params:oauth:token-type:jwt", "token_url": "https://sts.googleapis.com/v1/token", "credential_source": {"file": %q},
			"service_account_impersonation_url": "https://iamcredentials.googleapis.com/v1/projects/-/serviceAccounts/a@example.iam.gserviceaccount.com:generateAccessToken"}`, token))})
		w.gives("sts.googleapis.com", "hush-from-sts", "hush-token-of-a-ci")
		w.answers("iamcredentials.googleapis.com", func(req *http.Request, _ string) (int, string) {
			if req.Header.Get("Authorization") != "Bearer hush-from-sts" {
				w.Errorf("the account is asked for with %q", req.Header.Get("Authorization"))
			}
			return 200, fmt.Sprintf(`{"accessToken": "hush-from-the-account", "expireTime": %q}`, time.Now().Add(time.Hour).UTC().Format(time.RFC3339))
		})
	}},
	"google: federation in GitHub Actions": {provider: "google", at: pubsub, asked: 2, has: "Bearer hush-from-sts", prepare: func(w *world) {
		w.env(map[string]string{"GOOGLE_APPLICATION_CREDENTIALS": w.file("federation.json", `{"type": "external_account", "audience": "//iam.googleapis.com/projects/1/locations/global/workloadIdentityPools/a/providers/b",
			"subject_token_type": "urn:ietf:params:oauth:token-type:jwt", "token_url": "https://sts.googleapis.com/v1/token",
			"credential_source": {"url": "https://pipelines.actions.githubusercontent.com/a?audience=b", "headers": {"Authorization": "Bearer hush-of-the-job"}, "format": {"type": "json", "subject_token_field_name": "value"}}}`)})
		w.answers("pipelines.actions.githubusercontent.com", func(req *http.Request, _ string) (int, string) {
			if req.Header.Get("Authorization") != "Bearer hush-of-the-job" {
				w.Errorf("GitHub is asked with %q", req.Header.Get("Authorization"))
			}
			return 200, `{"value": "hush-token-of-a-job"}`
		})
		w.gives("sts.googleapis.com", "hush-from-sts", "hush-token-of-a-job")
	}},

	"github: GH_TOKEN": {provider: "github", at: "https://api.github.com/user", has: "Bearer hush-first", prepare: func(w *world) {
		w.env(map[string]string{"GH_TOKEN": "hush-first", "GITHUB_TOKEN": "hush-second", "GH_ENTERPRISE_TOKEN": "hush-of-another"})
		w.program("gh", "echo hush-third")
	}},
	"github: GITHUB_TOKEN": {provider: "github", at: "https://api.github.com/user", has: "Bearer hush-second", prepare: func(w *world) {
		w.env(map[string]string{"GITHUB_TOKEN": "hush-second", "GITHUB_ENTERPRISE_TOKEN": "hush-of-another"})
		w.program("gh", "echo hush-third")
	}},
	"github: gh": {provider: "github", at: "https://api.github.com/user", has: "Bearer hush-third", prepare: func(w *world) {
		w.program("gh", `[ "$*" = "auth token --hostname github.com" ] || exit 1; echo hush-third`)
	}},
	"github: a company on ghe.com": {provider: "github", at: "https://api.example.ghe.com/user", said: map[string]string{"server": "example.ghe.com"}, has: "Bearer hush-third", prepare: func(w *world) {
		w.program("gh", `[ "$*" = "auth token --hostname example.ghe.com" ] || exit 1; echo hush-third`)
	}},
	"github: a server of a company": {provider: "github", at: "https://github.example.com/api/v3/user", said: map[string]string{"server": "github.example.com"}, has: "Bearer hush-theirs", prepare: func(w *world) {
		w.env(map[string]string{"GITHUB_TOKEN": "hush-of-another", "GH_TOKEN": "hush-of-another", "GITHUB_ENTERPRISE_TOKEN": "hush-theirs"})
	}},
	"github: gh for a server of a company": {provider: "github", at: "https://github.example.com/api/v3/user", said: map[string]string{"server": "github.example.com"}, has: "Bearer hush-third", prepare: func(w *world) {
		w.env(map[string]string{"GITHUB_TOKEN": "hush-of-another"})
		w.program("gh", `[ "$*" = "auth token --hostname github.example.com" ] || exit 1; echo hush-third`)
	}},

	"cloudflare": {provider: "cloudflare", at: "https://api.cloudflare.com/client/v4/user", has: "Bearer hush-hush", prepare: func(w *world) { w.Setenv("CLOUDFLARE_API_TOKEN", "hush-hush") }},
	"datadog: DD_": {provider: "datadog", at: "https://api.datadoghq.eu/api/v1/monitor", said: map[string]string{"site": "datadoghq.eu"}, header: "DD-API-KEY", has: "hush-key-a", also: map[string]string{"DD-APPLICATION-KEY": "hush-key-b"}, prepare: func(w *world) {
		w.env(map[string]string{"DD_API_KEY": "hush-key-a", "DD_APP_KEY": "hush-key-b", "DATADOG_API_KEY": "hush-key-c", "DATADOG_APP_KEY": "hush-key-d"})
	}},
	"datadog: DATADOG_": {provider: "datadog", at: "https://api.datadoghq.com/api/v1/monitor", header: "DD-API-KEY", has: "hush-key-c", also: map[string]string{"DD-APPLICATION-KEY": "hush-key-d"}, prepare: func(w *world) {
		w.env(map[string]string{"DATADOG_API_KEY": "hush-key-c", "DATADOG_APP_KEY": "hush-key-d"})
	}},
	"digitalocean: DIGITALOCEAN_TOKEN": {provider: "digitalocean", at: "https://api.digitalocean.com/v2/vpcs", has: "Bearer hush-token-a", prepare: func(w *world) {
		w.env(map[string]string{"DIGITALOCEAN_TOKEN": "hush-token-a", "DIGITALOCEAN_ACCESS_TOKEN": "hush-token-b"})
	}},
	"digitalocean: DIGITALOCEAN_ACCESS_TOKEN": {provider: "digitalocean", at: "https://api.digitalocean.com/v2/vpcs", has: "Bearer hush-token-b", prepare: func(w *world) {
		w.env(map[string]string{"DIGITALOCEAN_ACCESS_TOKEN": "hush-token-b"})
	}},

	"aws: variables": {provider: "aws", at: ccapi, said: inFrankfurt, has: "Credential=AKIAHUSHVARIABLE/", also: map[string]string{"X-Amz-Security-Token": "hush-session"}, prepare: func(w *world) {
		w.env(map[string]string{"AWS_ACCESS_KEY_ID": "AKIAHUSHVARIABLE", "AWS_SECRET_ACCESS_KEY": "hush-key", "AWS_SESSION_TOKEN": "hush-session"})
	}},
	"aws: a profile": {provider: "aws", at: ccapi, said: inFrankfurt, has: "Credential=AKIAHUSHPROFILE/", prepare: func(w *world) {
		w.file(".aws/credentials", "[work]\naws_access_key_id = AKIAHUSHPROFILE\naws_secret_access_key = hush-hush\n")
		w.Setenv("AWS_PROFILE", "work")
	}},
	"aws: the program of a profile": {provider: "aws", at: ccapi, said: inFrankfurt, has: "Credential=ASIAHUSHPROGRAM/", prepare: func(w *world) {
		w.file("answer", `{"Version": 1, "AccessKeyId": "ASIAHUSHPROGRAM", "SecretAccessKey": "hush-key", "SessionToken": "hush-token"}`)
		w.program("a-login", "cat "+filepath.Join(w.home, "answer"))
		w.file(".aws/config", "[default]\ncredential_process = a-login\n")
	}},
	"aws: a role of a profile": {provider: "aws", at: ccapi, said: inFrankfurt, asked: 1, has: "Credential=ASIAHUSHROLE/", prepare: func(w *world) {
		w.file(".aws/config", "[default]\nrole_arn = arn:aws:iam::123456789012:role/made-up\nsource_profile = keys\n[profile keys]\naws_access_key_id = AKIAHUSHPROFILE\naws_secret_access_key = hush-hush\n")
		w.answers("sts.eu-central-1.amazonaws.com", func(_ *http.Request, body string) (int, string) {
			return assumed(w, body, "AssumeRole", "ASIAHUSHROLE")
		})
	}},
	"aws: a federation": {provider: "aws", at: ccapi, said: inFrankfurt, asked: 1, has: "Credential=ASIAHUSHWEB/", prepare: func(w *world) {
		w.env(map[string]string{"AWS_ROLE_ARN": "arn:aws:iam::123456789012:role/made-up", "AWS_WEB_IDENTITY_TOKEN_FILE": w.file("token", "hush-token-of-the-cluster")})
		w.answers("sts.eu-central-1.amazonaws.com", func(_ *http.Request, body string) (int, string) {
			return assumed(w, body, "AssumeRoleWithWebIdentity", "ASIAHUSHWEB")
		})
	}},
	"aws: single sign-on": {provider: "aws", at: ccapi, said: inFrankfurt, asked: 1, has: "Credential=ASIAHUSHSSO/", prepare: func(w *world) {
		w.file(".aws/config", "[default]\nsso_session = work\nsso_account_id = 123456789012\nsso_role_name = made-up\n[sso-session work]\nsso_region = eu-west-1\nsso_start_url = https://example.awsapps.com/start\n")
		// The name is the SHA-1 of the name of the session.
		w.file(".aws/sso/cache/"+sha1Of("work")+".json", fmt.Sprintf(`{"accessToken": "hush-sso-token", "expiresAt": %q}`, time.Now().Add(time.Hour).UTC().Format(time.RFC3339)))
		w.answers("portal.sso.eu-west-1.amazonaws.com", func(req *http.Request, _ string) (int, string) {
			if req.Header.Get("X-Amz-Sso_bearer_token") != "hush-sso-token" {
				w.Errorf("SSO is asked with %v", req.Header)
			}
			return 200, fmt.Sprintf(`{"roleCredentials": {"accessKeyId": "ASIAHUSHSSO", "secretAccessKey": "hush-key", "sessionToken": "hush-token", "expiration": %d}}`, time.Now().Add(time.Hour).UnixMilli())
		})
	}},
	"aws: the role of the machine": {provider: "aws", at: ccapi, said: inFrankfurt, asked: 4, has: "Credential=ASIAHUSHMACHINE/", prepare: func(w *world) {
		w.answers(imds, func(req *http.Request, _ string) (int, string) {
			switch path := strings.Trim(req.URL.Path, "/"); path {
			case "latest/api/token":
				return 200, "hush-token"
			case "latest/meta-data/iam/security-credentials":
				return 200, "a-role"
			case "latest/meta-data/iam/security-credentials/a-role":
				return 200, credentialsJSON("ASIAHUSHMACHINE")
			}
			return 404, ""
		})
	}},
	"aws: the role of a container": {provider: "aws", at: ccapi, said: inFrankfurt, asked: 1, has: "Credential=ASIAHUSHCONTAINER/", prepare: func(w *world) {
		w.Setenv("AWS_CONTAINER_CREDENTIALS_RELATIVE_URI", "/v2/credentials/1")
		w.answers("http://169.254.170.2", func(*http.Request, string) (int, string) { return 200, credentialsJSON("ASIAHUSHCONTAINER") })
	}},
}

const ccapi = "https://cloudcontrolapi.eu-central-1.amazonaws.com/"

var inFrankfurt = map[string]string{"region": "eu-central-1"}

func credentialsJSON(id string) string {
	return fmt.Sprintf(`{"Code": "Success", "Type": "AWS-HMAC", "AccessKeyId": %q, "SecretAccessKey": "hush-key", "Token": "hush-token", "Expiration": %q}`, id, time.Now().Add(time.Hour).UTC().Format(time.RFC3339))
}

func assumed(w *world, body, action, id string) (int, string) {
	if q, _ := url.ParseQuery(body); q.Get("Action") != action {
		w.Errorf("STS is asked for %s", q.Get("Action"))
	}
	return 200, fmt.Sprintf(`<%[1]sResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><%[1]sResult><Credentials><AccessKeyId>%s</AccessKeyId><SecretAccessKey>hush-key</SecretAccessKey><SessionToken>hush-token</SessionToken><Expiration>%s</Expiration></Credentials></%[1]sResult></%[1]sResponse>`,
		action, id, time.Now().Add(time.Hour).UTC().Format(time.RFC3339))
}

// TestWays is every way to log in, with a stand-in for it and nothing else in the
// machine.
func TestWays(t *testing.T) {
	for name, x := range ways {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			x.prepare(w)
			built, err := Build(x.provider, map[string]any{"service": "cloudcontrolapi"})
			if err != nil {
				t.Fatal(err)
			}
			v := valuesOf(t, x.provider, x.said)
			placed := built.(restexec.Placed).For(v, mayOf(t, x.provider, v))
			if len(w.got) > 0 {
				t.Error("it asked for a login before a request needed one")
			}
			for range 3 {
				req, _ := http.NewRequest("GET", x.at, nil)
				if err := placed.Apply(req); err != nil {
					t.Fatal(err)
				}
				header := x.header
				if header == "" {
					header = "Authorization"
				}
				if got := req.Header.Get(header); got != x.has && !(x.provider == "aws" && strings.Contains(got, x.has) && strings.Contains(got, "/eu-central-1/cloudcontrolapi/aws4_request")) {
					t.Errorf("%s is %q and not %q", header, got, x.has)
				}
				for name, want := range x.also {
					if got := req.Header.Get(name); got != want {
						t.Errorf("%s is %q and not %q", name, got, want)
					}
				}
			}
			if len(w.got) != x.asked {
				for _, req := range w.got {
					t.Log(req.Method, req.Host, req.URL)
				}
				t.Errorf("a login took %d requests and not %d", len(w.got), x.asked)
			}
			if tried := offline.Tried(); len(tried) > 0 {
				t.Errorf("it also tried %v", tried)
			}
		})
	}
	all := map[string]bool{}
	for _, x := range ways {
		all[x.provider] = true
	}
	for _, provider := range append(slices.Collect(maps.Keys(owns)), "aws") {
		if !all[provider] && provider != "kubernetes" { // it has a test of its own
			t.Errorf("no way to log in at %s is tested", provider)
		}
	}
}

// Without a login the error says what to do, for each provider.
func TestNoLogin(t *testing.T) {
	for provider, x := range map[string]struct{ at, do string }{
		"aws":          {ccapi, "aws sso login"},
		"azure":        {arm, "az login"},
		"google":       {pubsub, "gcloud auth application-default login"},
		"github":       {"https://api.github.com/user", "gh auth login"},
		"kubernetes":   {"https://k8s.example.com:6443/api", "kubectl config get-contexts"},
		"cloudflare":   {"https://api.cloudflare.com/client/v4/user", "Set CLOUDFLARE_API_TOKEN"},
		"datadog":      {"https://api.datadoghq.com/api/v1/monitor", "Set DD_API_KEY and DD_APP_KEY"},
		"digitalocean": {"https://api.digitalocean.com/v2/vpcs", "Set DIGITALOCEAN_TOKEN"},
	} {
		t.Run(provider, func(t *testing.T) {
			w := newWorld(t)
			w.nowhere()
			w.program("az", "echo made-up-in-an-error >&2; exit 1")
			w.program("gh", "echo made-up-in-an-error >&2; exit 1")
			said := map[string]string{}
			switch provider {
			case "aws":
				said = inFrankfurt
			case "kubernetes":
				said["server"] = "https://k8s.example.com:6443"
			}
			req, err := w.apply(provider, x.at, said)
			if err == nil || !strings.Contains(err.Error(), x.do) || strings.Contains(err.Error(), "made-up-in") || len(req.Header) != 0 {
				t.Errorf("%v, with %v", err, req.Header)
			}
			t.Log(err)
		})
	}
}

func mustURL(t *testing.T, s string) *url.URL {
	t.Helper()
	u, err := url.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

// everyLogin is a machine in which each cloud has a login.
func everyLogin(w *world) {
	w.env(map[string]string{
		"AWS_ACCESS_KEY_ID": "AKIAMADEUP", "AWS_SECRET_ACCESS_KEY": "made-up", "GH_TOKEN": "made-up", "GH_ENTERPRISE_TOKEN": "made-up", "CLOUDFLARE_API_TOKEN": "made-up",
		"DD_API_KEY": "made-up", "DD_APP_KEY": "made-up", "DIGITALOCEAN_TOKEN": "made-up", "GOOGLE_APPLICATION_CREDENTIALS": w.file("person", aPerson),
		"AZURE_TENANT_ID": tenant, "AZURE_CLIENT_ID": "made-up", "AZURE_CLIENT_SECRET": "made-up",
	})
	w.file(".kube/config", kubeconfigOf("https://k8s.example.com", "", "token: made-up"))
}

func sha1Of(s string) string { return fmt.Sprintf("%x", sha1.Sum([]byte(s))) }

// TestNoAnswer is that who gives the login is away: each connection is closed without
// an answer. The error says so, and a wait goes on.
func TestNoAnswer(t *testing.T) {
	asked := 0
	for name, x := range ways {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.fail = "closes"
			x.prepare(w)
			_, err := w.apply(x.provider, x.at, x.said)
			if len(w.got) == 0 {
				return // this way asks nobody
			}
			asked++
			var p *problem
			if !errors.As(err, &p) || !p.later || !strings.Contains(p.text, "the connection ended without an answer from "+w.got[0].Host) {
				t.Errorf("it says %v, and that it can be there later is %v", err, p != nil && p.later)
			}
		})
	}
	if asked < 8 {
		t.Errorf("only %d ways ask somebody", asked)
	}
}

// A certificate that isn't trusted doesn't get better with waiting.
func TestACertificateThatIsNotTrusted(t *testing.T) {
	err := &url.Error{Op: "POST", URL: "https://login.example.com/hush", Err: &tls.CertificateVerificationError{Err: x509.UnknownAuthorityError{}}}
	if text, later := saysHTTP(err); later || text != "the certificate of login.example.com isn't one that this machine trusts" {
		t.Errorf("it says %q, and that it can be there later is %v", text, later)
	}
}
