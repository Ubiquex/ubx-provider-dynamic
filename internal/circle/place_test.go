package circle

import (
	"bufio"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/ubiquex/ubx-provider-dynamic/internal/hosts"
	"github.com/ubiquex/ubx-provider-dynamic/internal/published"
	"github.com/ubiquex/ubx-provider-dynamic/internal/snapshot"
	"github.com/ubiquex/ubx-provider-dynamic/internal/standin"
)

// placement is what TestPlace does with a provider: a type, the settings, and where
// its requests have to go.
type placement struct {
	typeName, member string
	// env are the variables of its login, all of them made up. {dir} is a folder with
	// files.
	env   map[string]string
	files map[string]string
	// at is where the thing is, with a value of the setting that it is made in: a
	// host and a part of the path. login is what a request has as its login there.
	at func(value string) (host, path string)
	// login is a header of each request, with a part of what is in it.
	login func(value, host string) (header, has string)
	needs snapshot.Needs
	// asks are the hosts that give a login, and others the ones in talks_to that
	// this run has no reason to go to.
	asks, others []string
	// unread are the variables that a login of another kind reads.
	unread []string
	// instead is another login, for the runs with the settings in elsewhere.
	instead map[string]string
	// elsewhere are other settings, with the host of each.
	elsewhere map[string]map[string]string
}

const aTenant = "11111111-1111-1111-1111-111111111111"

var awsLogins = []string{"*.signin.amazonaws-eusc.eu", "*.signin.amazonaws-us-gov.com", "*.signin.amazonaws.cn", "*.signin.aws.amazon.com"}

func bearer(token string) func(string, string) (string, string) {
	return func(string, string) (string, string) { return "Authorization", "Bearer " + token }
}

var places = map[string]placement{
	"kubernetes": {
		typeName: "kubernetes_core_config_map", member: "kubernetes",
		env: map[string]string{"KUBECONFIG": "{dir}/kubeconfig"},
		files: map[string]string{"kubeconfig": `{contexts: [{name: a, context: {cluster: a, user: a}}, {name: b, context: {cluster: b, user: b}}],
			clusters: [{name: a, cluster: {server: "https://kubernetes.example.invalid"}}, {name: b, cluster: {server: "https://10.0.0.1:6443"}}],
			users: [{name: a, user: {token: made-up-a}}, {name: b, user: {token: made-up-b}}]}`},
		at: func(v string) (string, string) { return "kubernetes.example.invalid", "/namespaces/" + v + "/" },
		login: func(_, host string) (string, string) {
			return "Authorization", map[string]string{"kubernetes.example.invalid": "Bearer made-up-a", "10.0.0.1:6443": "Bearer made-up-b"}[host]
		},
		unread:    []string{"KUBERNETES_SERVICE_HOST", "KUBERNETES_SERVICE_PORT"}, // in a cluster
		needs:     snapshot.Needs{Environment: []string{"KUBECONFIG", "KUBERNETES_SERVICE_HOST", "KUBERNETES_SERVICE_PORT"}, TalksTo: []string{}, Stays: []string{"server"}},
		elsewhere: map[string]map[string]string{"10.0.0.1:6443": {"server": "https://10.0.0.1:6443"}},
	},
	"github": {
		typeName: "github_actions_variable", member: "github",
		env: map[string]string{"GITHUB_TOKEN": "made-up-token", "GITHUB_ENTERPRISE_TOKEN": "made-up-of-a-company"},
		at:  func(v string) (string, string) { return "api.github.com", "/repos/" + v + "/" },
		login: func(_, host string) (string, string) {
			if host == "github.example.com" {
				return "Authorization", "Bearer made-up-of-a-company"
			}
			return "Authorization", "Bearer made-up-token"
		},
		unread:    []string{"GH_CONFIG_DIR"}, // gh reads it
		needs:     snapshot.Needs{Environment: []string{"GH_TOKEN", "GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN", "GH_CONFIG_DIR"}, TalksTo: []string{"api.github.com"}, Stays: []string{"server"}},
		elsewhere: map[string]map[string]string{"github.example.com": {"server": "github.example.com"}, "api.example.ghe.com": {"server": "example.ghe.com"}},
	},
	"datadog": {
		typeName: "datadog_monitor", member: "datadog",
		env:   map[string]string{"DATADOG_API_KEY": "made-up-key", "DATADOG_APP_KEY": "another-made-up-key"},
		at:    func(string) (string, string) { return "api.datadoghq.com", "/api/v1/monitor" },
		login: func(_, _ string) (string, string) { return "DD-API-KEY", "made-up-key" },
		needs: snapshot.Needs{Environment: []string{"DD_API_KEY", "DATADOG_API_KEY", "DD_APP_KEY", "DATADOG_APP_KEY"}, Stays: []string{"site"},
			TalksTo: []string{"api.ap1.datadoghq.com", "api.ap2.datadoghq.com", "api.datadoghq.com", "api.datadoghq.eu", "api.ddog-gov.com", "api.uk1.datadoghq.com", "api.us2.ddog-gov.com", "api.us3.datadoghq.com", "api.us5.datadoghq.com"}},
		others:    []string{"api.ap1.datadoghq.com", "api.ap2.datadoghq.com", "api.ddog-gov.com", "api.uk1.datadoghq.com", "api.us2.ddog-gov.com", "api.us3.datadoghq.com"},
		elsewhere: map[string]map[string]string{"api.us5.datadoghq.com": {"site": "us5.datadoghq.com"}, "api.datadoghq.eu": {"site": "datadoghq.eu"}},
	},
	"digitalocean": {
		typeName: "digitalocean_vpc", member: "digitalocean",
		env:   map[string]string{"DIGITALOCEAN_ACCESS_TOKEN": "made-up"},
		login: bearer("made-up"),
		at:    func(string) (string, string) { return "api.digitalocean.com", "/v2/vpcs" },
		needs: snapshot.Needs{Environment: []string{"DIGITALOCEAN_TOKEN", "DIGITALOCEAN_ACCESS_TOKEN"}, TalksTo: []string{"api.digitalocean.com"}, Stays: []string{"team_uuid"}},
	},
	"cloudflare": {
		typeName: "cloudflare_queue", member: "cloudflare",
		env:   map[string]string{"CLOUDFLARE_API_TOKEN": "made-up"},
		login: bearer("made-up"),
		at:    func(v string) (string, string) { return "api.cloudflare.com", "/client/v4/accounts/" + v + "/" },
		needs: snapshot.Needs{Environment: []string{"CLOUDFLARE_API_TOKEN"}, TalksTo: []string{"api.cloudflare.com"}, Stays: []string{}},
	},
	"google": {
		typeName: "google_pubsub_topic", member: "google_pubsub",
		// The login of a person. X-Goog-User-Project is the project of the settings, and
		// went looks at the token.
		env:    map[string]string{"CLOUDSDK_CONFIG": "{dir}"},
		files:  map[string]string{"application_default_credentials.json": `{"type": "authorized_user", "client_id": "made-up", "client_secret": "made-up", "refresh_token": "made-up"}`},
		at:     func(v string) (string, string) { return "pubsub.googleapis.com", "/projects/" + v + "/" },
		login:  bearer("made-up-by-the-login"),
		needs:  snapshot.Needs{Environment: []string{"GOOGLE_APPLICATION_CREDENTIALS", "CLOUDSDK_CONFIG"}, TalksTo: []string{"*.actions.githubusercontent.com", "*.googleapis.com"}, Stays: []string{}},
		asks:   []string{"oauth2.googleapis.com"},
		others: []string{"*.actions.githubusercontent.com"},
	},
	"azure": {
		typeName: "azure_compute_availability_set", member: "azure",
		env:   map[string]string{"AZURE_TENANT_ID": aTenant, "AZURE_CLIENT_ID": "made-up", "AZURE_CLIENT_SECRET": "made-up-secret"},
		at:    func(v string) (string, string) { return "management.azure.com", "/subscriptions/" + v + "/" },
		login: bearer("made-up-by-the-login"),
		// Of a machine of Azure, and of az.
		unread: []string{"AZURE_CLIENT_CERTIFICATE_PASSWORD", "IDENTITY_ENDPOINT", "IDENTITY_HEADER", "IMDS_ENDPOINT", "MSI_ENDPOINT", "AZURE_CONFIG_DIR"},
		needs: snapshot.Needs{Environment: []string{"AZURE_TENANT_ID", "AZURE_CLIENT_ID", "AZURE_CLIENT_SECRET", "AZURE_CLIENT_CERTIFICATE_PATH", "AZURE_CLIENT_CERTIFICATE_PASSWORD", "AZURE_FEDERATED_TOKEN_FILE",
			"IDENTITY_ENDPOINT", "IDENTITY_HEADER", "IMDS_ENDPOINT", "MSI_ENDPOINT", "AZURE_CONFIG_DIR"}, TalksTo: []string{"login.microsoftonline.com", "management.azure.com"}, Stays: []string{"tenant_id"}},
		asks: []string{"login.microsoftonline.com"},
	},
	"aws": {
		typeName: "aws_sqs_queue", member: "aws",
		env:   map[string]string{"AWS_CONFIG_FILE": "{dir}/aws-config", "AWS_PROFILE": "made-up"},
		files: map[string]string{"aws-config": "[profile made-up]\nrole_arn = arn:aws:iam::123456789012:role/made-up\nsource_profile = keys\n[profile keys]\naws_access_key_id = AKIAMADEUP\naws_secret_access_key = made-up\n"},
		at:    func(v string) (string, string) { return "cloudcontrolapi." + v + ".amazonaws.com", "/" },
		login: func(v, _ string) (string, string) {
			return "Authorization", "/" + v + "/cloudcontrolapi/aws4_request"
		},
		needs: snapshot.Needs{Stays: []string{"account_id"},
			TalksTo: append([]string{"*.amazonaws.com", "*.amazonaws.com.cn", "*.amazonaws.eu"}, awsLogins...),
			Environment: []string{"AWS_PROFILE", "AWS_DEFAULT_PROFILE", "AWS_CONFIG_FILE", "AWS_SHARED_CREDENTIALS_FILE",
				"AWS_ACCESS_KEY_ID", "AWS_ACCESS_KEY", "AWS_SECRET_ACCESS_KEY", "AWS_SECRET_KEY", "AWS_SESSION_TOKEN",
				"AWS_ROLE_ARN", "AWS_ROLE_SESSION_NAME", "AWS_WEB_IDENTITY_TOKEN_FILE", "AWS_LOGIN_CACHE_DIRECTORY",
				"AWS_CONTAINER_CREDENTIALS_FULL_URI", "AWS_CONTAINER_CREDENTIALS_RELATIVE_URI",
				"AWS_CONTAINER_AUTHORIZATION_TOKEN", "AWS_CONTAINER_AUTHORIZATION_TOKEN_FILE", "AWS_EC2_METADATA_DISABLED"}},
		// The role of the profile is asked for in the region of the stack.
		asks:    []string{"sts.eu-central-1.amazonaws.com", "sts.us-west-2.amazonaws.com"},
		instead: map[string]string{"AWS_ACCESS_KEY_ID": "AKIAMADEUP", "AWS_SECRET_ACCESS_KEY": "made-up", "AWS_SESSION_TOKEN": "made-up"},
		others:  awsLogins,
		// aws login, and a container or a machine of AWS.
		unread: []string{"AWS_LOGIN_CACHE_DIRECTORY", "AWS_CONTAINER_AUTHORIZATION_TOKEN_FILE"},
		elsewhere: map[string]map[string]string{
			"cloudcontrolapi.cn-north-1.amazonaws.com.cn": {"region": "cn-north-1"},
			"cloudcontrolapi.us-gov-west-1.amazonaws.com": {"region": "us-gov-west-1"},
			"cloudcontrolapi.eusc-de-east-1.amazonaws.eu": {"region": "eusc-de-east-1"},
		},
	},
}

// given are the variables that ubx gives every provider, and those between it and
// a plugin.
var given = []string{"PATH", "HOME", "USER", "TMPDIR", "HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy", "NO_PROXY", "no_proxy", "REQUEST_METHOD", "SSL_CERT_FILE", "SSL_CERT_DIR",
	"UBX_TEST_SERVE", "UBX_DYNAMIC_PROVIDER_NAME", "UBX_SNAPSHOT_PATH", "TF_PLUGIN_MAGIC_COOKIE"}

// unneeded are the variables that a library reads and that change nothing about
// who logs in, by how they begin: how go-plugin and tfplugin's own library talk and
// log, and in the SDK of AWS how often it tries again, which form an address has,
// and the region, which a setting says here.
var unneeded = []string{"PLUGIN_", "TF_", "GRPC_", "GODEBUG",
	"MSAL_FORCE_REGION", "AZURE_REGIONAL_AUTHORITY_NAME", // another host for the login of Azure, and only that of the world is declared
	"AWS_ACCOUNT_ID", "AWS_APP_ID", "AWS_AUTH_SCHEME_PREFERENCE", "AWS_CA_BUNDLE", "AWS_DEFAULTS_MODE", "AWS_DEFAULT_REGION", "AWS_DISABLE_", "AWS_EC2_METADATA_SERVICE_", "AWS_EC2_METADATA_V1_DISABLED",
	"AWS_ENABLE_ENDPOINT_DISCOVERY", "AWS_ENDPOINT_URL", "AWS_EXECUTION_ENV", "AWS_IGNORE_CONFIGURED_ENDPOINT_URLS", "AWS_LAMBDA_FUNCTION_NAME", "AWS_MAX_ATTEMPTS", "AWS_NEW_RETRIES_", "AWS_REGION", "AWS_REQUEST_",
	"AWS_RESPONSE_", "AWS_RESTRICT_FILE_PERMISSIONS", "AWS_RETRY_MODE", "AWS_S3_", "AWS_SDK_UA_APP_ID", "AWS_SIGV4", "AWS_USE_", "_X_AMZN_TRACE_ID"}

// internet is a proxy that is every host. It ends the TLS of each request itself,
// writes down where it was to go, and hands it to a stand-in. Nothing goes on from
// it.
type internet struct {
	*httptest.Server
	ca     *x509.Certificate
	key    *ecdsa.PrivateKey
	answer http.Handler // what is behind every host

	mu  sync.Mutex
	got []*http.Request
}

func newInternet(t *testing.T, dir string, answer http.Handler) *internet {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ca := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "a test"}, NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	raw, err := x509.CreateCertificate(rand.Reader, ca, ca, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "ca.pem"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: raw}), 0o644); err != nil {
		t.Fatal(err)
	}
	n := &internet{ca: ca, key: key, answer: answer}
	n.Server = httptest.NewServer(n)
	t.Cleanup(n.Close)
	return n
}

func (n *internet) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodConnect {
		n.note(req) // without https
		http.Error(w, "without TLS", http.StatusBadRequest)
		return
	}
	conn, _, err := w.(http.Hijacker).Hijack()
	if err != nil {
		return
	}
	defer conn.Close()
	io.WriteString(conn, "HTTP/1.1 200 OK\r\n\r\n")
	host, _, _ := net.SplitHostPort(req.Host)
	leaf := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), NotAfter: time.Now().Add(time.Hour), DNSNames: []string{host}}
	if ip := net.ParseIP(host); ip != nil {
		leaf.DNSNames, leaf.IPAddresses = nil, []net.IP{ip}
	}
	raw, err := x509.CreateCertificate(rand.Reader, leaf, n.ca, &n.key.PublicKey, n.key)
	if err != nil {
		return
	}
	inside := tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{raw}, PrivateKey: n.key}}})
	r := bufio.NewReader(inside)
	for {
		one, err := http.ReadRequest(r)
		if err != nil {
			return
		}
		one.URL.Scheme, one.URL.Host = "https", strings.TrimSuffix(req.Host, ":443")
		n.note(one)
		rec := httptest.NewRecorder()
		n.answer.ServeHTTP(rec, one)
		io.Copy(io.Discard, one.Body)
		resp := rec.Result()
		resp.ContentLength = int64(rec.Body.Len())
		if err := resp.Write(inside); err != nil {
			return
		}
	}
}

func (n *internet) note(req *http.Request) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.got = append(n.got, req)
}

// since are the requests after the first ones.
func (n *internet) since(had int) []*http.Request {
	n.mu.Lock()
	defer n.mu.Unlock()
	return slices.Clone(n.got[had:])
}

// logins answers for the hosts that give a login, with a made-up one.
func logins(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch {
		case strings.HasSuffix(req.URL.Path, "/.well-known/openid-configuration"):
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"token_endpoint": "https://login.microsoftonline.com/%[1]s/oauth2/v2.0/token", "authorization_endpoint": "https://login.microsoftonline.com/%[1]s/oauth2/v2.0/authorize", "issuer": "https://login.microsoftonline.com/%[1]s/v2.0"}`, aTenant)
		case req.URL.Host == "login.microsoftonline.com" || req.URL.Host == "oauth2.googleapis.com":
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"access_token": "made-up-by-the-login", "token_type": "Bearer", "expires_in": 3600}`)
		case strings.HasPrefix(req.URL.Host, "sts."):
			w.Header().Set("Content-Type", "text/xml")
			fmt.Fprintf(w, `<AssumeRoleResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><AssumeRoleResult><Credentials><AccessKeyId>ASIAMADEUP</AccessKeyId><SecretAccessKey>made-up-by-sts</SecretAccessKey><SessionToken>made-up</SessionToken><Expiration>%s</Expiration></Credentials></AssumeRoleResult></AssumeRoleResponse>`,
				time.Now().Add(time.Hour).UTC().Format(time.RFC3339))
		default:
			next.ServeHTTP(w, req)
		}
	})
}

// atPlace is a provider with one of its types, started by launch as ubx does it: the
// addresses and the logins of the published snapshot stay as they are.
type atPlace struct {
	placement
	name string
	s    *Snapshot // for the stand-in of the type
	def  definition
	dir  string // has the snapshot
	net  *internet
	read map[string]bool // the variables that a run has read
	log  io.Writer       // what the provider writes there
	bare bool            // it starts with nothing in its environment, also no proxy
}

func openPlace(t *testing.T, name string) *atPlace {
	t.Helper()
	published, err := snapshot.LoadSplit(published.Dir(t, name))
	if err != nil {
		t.Fatal(err)
	}
	x := &atPlace{placement: places[name], name: name, dir: t.TempDir(), read: map[string]bool{}}
	member := published.Members[x.member]
	if member == nil {
		t.Fatalf("%s has no %s", name, x.member)
	}
	needs := published.Needs
	if needs == nil { // it is from before UBI-399
		made, err := snapshot.AssembleGroup(name, published, published.Members, nil, published.Exclude)
		if err != nil {
			t.Fatal(err)
		}
		needs = made.Needs
	}
	if name == "aws" { // one type of 1,300, or it takes a minute to start
		var all map[string]json.RawMessage
		if err := json.Unmarshal(member.RawSpec, &all); err != nil {
			t.Fatal(err)
		}
		one, err := json.Marshal(map[string]json.RawMessage{"AWS::SQS::Queue": all["AWS::SQS::Queue"]})
		if err != nil {
			t.Fatal(err)
		}
		small := *member
		small.RawSpec = one
		member = &small
	}
	snap, err := snapshot.AssembleGroup(name, nil, map[string]*snapshot.MemberSnapshot{x.member: member}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	snap.Needs = needs
	if err := snapshot.SaveSplit(x.dir, snap); err != nil {
		t.Fatal(err)
	}
	x.s = &Snapshot{name: name, snap: snap, defs: map[string][]definition{}, apis: map[string]*standin.Standin{}}
	if err := x.s.define(); err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(x.s.defs[x.member], func(d definition) bool { return d.name == x.typeName })
	if i < 0 {
		t.Fatalf("%s has no %s", x.member, x.typeName)
	}
	x.def = x.s.defs[x.member][i]
	var behind http.Handler = x.s.aws
	if x.s.aws == nil {
		behind = x.s.apis[x.member]
	}
	// The stand-in has the paths of the spec, and an address can have a path too.
	x.net = newInternet(t, x.dir, logins(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		before := ""
		for _, one := range []string{"/client/v4", "/api/v3"} {
			if (name == "cloudflare" || name == "github") && strings.HasPrefix(req.URL.Path, one+"/") {
				before = one
			}
		}
		http.StripPrefix(before, behind).ServeHTTP(w, req)
	})))
	for file, text := range x.files {
		if err := os.WriteFile(filepath.Join(x.dir, file), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return x
}

// start runs the provider with the variables of ubx, those in needs, and nothing
// else, and with these settings.
func (x *atPlace) start(t *testing.T, binary string, said map[string]string) (*round, func()) {
	t.Helper()
	log := filepath.Join(t.TempDir(), "read")
	cmd := exec.Command(binary, "-test.run=^TestServe$", "-test.testlogfile="+log)
	cmd.Dir, cmd.Stderr = t.TempDir(), x.log
	cmd.Env = []string{"UBX_TEST_SERVE=1", "UBX_DYNAMIC_PROVIDER_NAME=" + x.name, "UBX_SNAPSHOT_PATH=" + x.dir,
		"HOME=" + cmd.Dir, "TMPDIR=" + os.TempDir(), "HTTPS_PROXY=" + x.net.URL, "HTTP_PROXY=" + x.net.URL, "SSL_CERT_FILE=" + filepath.Join(x.dir, "ca.pem")}
	if x.bare {
		cmd.Env = cmd.Env[:3]
	}
	for name, v := range x.env {
		if !slices.Contains(x.needs.Environment, name) {
			t.Errorf("%s isn't in needs, so ubx doesn't give it", name)
		}
		cmd.Env = append(cmd.Env, name+"="+strings.ReplaceAll(v, "{dir}", x.dir))
	}
	p, err := launch(cmd, said)
	if err != nil {
		t.Fatal(err)
	}
	r := &round{ctx: t.Context(), p: p, def: x.def, schema: p.schemas[x.typeName]}
	if x.s.aws != nil {
		r.api = x.s.aws.Type(x.def.readAt)
	} else {
		one := x.s.apis[x.member]
		one.Spell, one.Login = snake, said["owner"]
		r.api, p.patience = one, time.Minute
	}
	p.log = func(string) []standin.Exchange { return r.api.Log() }
	return r, func() {
		p.stop()
		raw, err := os.ReadFile(log)
		if err != nil {
			t.Error(err)
		}
		for line := range strings.Lines(string(raw)) {
			if name, ok := strings.CutPrefix(strings.TrimSpace(line), "getenv "); ok {
				x.read[name] = true
			}
		}
	}
}

// create makes one with the smallest input, without what a setting stands for or
// with another value of it.
func (r *round) create(another bool) (tftypes.Value, error) {
	in, err := r.api.Smallest(r.def.method, r.def.createPath, r.def.readAt)
	if err != nil {
		return tftypes.Value{}, err
	}
	r.api.Reset()
	r.in, r.full, r.out = in, another, Result{}
	r.api.Adopting(in.Param)
	written, stopped := r.write(in)
	if stopped {
		return tftypes.Value{}, errors.New(r.out.Detail)
	}
	plan, err := planned(r.schema, written)
	if err != nil {
		return tftypes.Value{}, err
	}
	return r.p.apply(r.ctx, r.def.name, tftypes.NewValue(r.schema.object, nil), plan)
}

// went is that every request since then went to where a thing with this value is,
// with its login, and that there was one.
func (x *atPlace) went(t *testing.T, had int, what, value, host string) {
	t.Helper()
	at, path := x.at(value)
	if host == "" {
		host = at
	}
	n := 0
	for _, req := range x.net.since(had) {
		if slices.Contains(x.asks, req.URL.Host) {
			continue
		}
		n++
		if req.URL.Host != host || !strings.Contains(req.URL.Path+"/", path) {
			t.Errorf("%s: %s %s, and it has to be %s with %s", what, req.Method, req.URL, host, path)
		}
		if x.login == nil {
			continue
		}
		if header, has := x.login(value, req.URL.Host); !strings.Contains(req.Header.Get(header), has) {
			t.Errorf("%s: %s has %q and not %q", what, header, req.Header.Get(header), has)
		}
	}
	if n == 0 {
		t.Errorf("%s: no request went out", what)
	}
}

// TestPlace runs the program against the addresses of the published snapshots, with
// made-up logins and a proxy that is the whole internet.
func TestPlace(t *testing.T) {
	binary := placed(t)
	for _, one := range published.All() {
		t.Run(one.Name, func(t *testing.T) {
			t.Parallel()
			testPlace(t, binary, one.Name)
		})
	}
}

// placed builds the program as a test, and looks whether it uses the proxy. That is
// with an address that can't exist. If the proxy isn't used, nothing goes on here,
// and so nothing gets to a real API.
func placed(t *testing.T) string {
	t.Helper()
	published.Dir(t, "kubernetes") // skips before anything is built
	binary := filepath.Join(t.TempDir(), "provider.test")
	if out, err := exec.Command("go", "test", "-c", "-o", binary, "github.com/ubiquex/ubx-provider-dynamic/cmd/ubx-provider-dynamic").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	x := openPlace(t, "kubernetes")
	r, stop := x.start(t, binary, Said["kubernetes"])
	defer stop()
	if _, err := r.create(false); err != nil || len(x.net.since(0)) == 0 {
		t.Fatalf("the proxy isn't used: %v", err)
	}
	return binary
}

func testPlace(t *testing.T, binary, name string) {
	x := openPlace(t, name)
	manifest, err := snapshot.LoadSplit(x.dir)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := jsonOf(manifest.Needs), jsonOf(x.needs); got != want {
		t.Errorf("needs is\n%s, and it was to be\n%s", got, want)
	}

	value, another := "", ""
	if len(x.def.stands) > 0 {
		value, another = x.def.stands[0].said, x.def.stands[0].another
	}
	later := map[string]string{} // the settings of the stack later, with another default
	for name, v := range Said[name] {
		if later[name] = v; Another[name] != "" {
			later[name] = Another[name]
		}
	}

	first, stop := x.start(t, binary, Said[name])
	had := len(x.net.since(0))
	made, err := first.create(false)
	if err != nil {
		t.Fatal(err)
	}
	x.went(t, had, "a create without the attribute", value, "")
	if wrong := first.stood(made); wrong != "" {
		t.Error(wrong)
	}

	second, stopSecond := x.start(t, binary, later)
	second.in = first.in
	had = len(x.net.since(0))
	state, err := second.p.read(second.ctx, x.typeName, made)
	if err != nil || state.IsNull() {
		t.Fatalf("a read with other settings: %v, %v", plain(state), err)
	}
	x.went(t, had, "a read with other settings", value, "")
	changes, reason := second.api.Changes(x.def.readAt, first.in)
	if reason != "" {
		t.Fatal(reason)
	}
	change, next, err := second.pick(state, changes)
	if err != nil {
		t.Fatal(err)
	}
	had = len(x.net.since(0))
	if state, err = second.p.apply(second.ctx, x.typeName, state, next); err != nil {
		t.Fatal(err)
	}
	if state, err = second.p.read(second.ctx, x.typeName, state); err != nil {
		t.Fatal(err)
	}
	if !second.api.Shows(change) {
		t.Errorf("%s didn't change", strings.Join(change.Path, "."))
	}
	x.went(t, had, "a change with other settings", value, "")
	had = len(x.net.since(0))
	if second.remove(state) {
		t.Errorf("a delete with other settings: %s", second.out.Detail)
	}
	x.went(t, had, "a delete with other settings", value, "")
	stopSecond()

	if another != "" {
		had = len(x.net.since(0))
		if x.s.aws == nil {
			x.s.apis[x.member].Login = Another["owner"]
		}
		if made, err = first.create(true); err != nil {
			t.Fatal(err)
		}
		if wrong := first.stood(made); wrong != "" {
			t.Error(wrong)
		}
		x.went(t, had, "a create with another value", another, "")
	}
	stop()

	if x.instead != nil {
		x.env = x.instead
	}
	for host, settings := range x.elsewhere {
		said := map[string]string{}
		for _, more := range []map[string]string{Said[name], settings} {
			for name, v := range more {
				said[name] = v
			}
		}
		if name == "aws" {
			value = said["region"]
		}
		r, stop := x.start(t, binary, said)
		had = len(x.net.since(0))
		if _, err := r.create(false); err != nil {
			t.Errorf("%v: %v", settings, err)
		}
		x.went(t, had, fmt.Sprint(settings), value, host)
		stop()
	}

	x.compare(t)
}

// compare is needs with what the runs have read and where they have sent.
func (x *atPlace) compare(t *testing.T) {
	t.Helper()
	for name := range x.read {
		if !slices.Contains(x.needs.Environment, name) && !slices.Contains(given, name) &&
			!slices.ContainsFunc(unneeded, func(begins string) bool { return strings.HasPrefix(name, begins) }) {
			t.Errorf("it reads %s, and that isn't in needs", name)
		}
	}
	for _, name := range x.needs.Environment {
		if x.read[name] == slices.Contains(x.unread, name) {
			t.Errorf("%s is in needs, and that it is read is %v", name, x.read[name])
		}
	}
	went := map[string]bool{}
	for _, req := range x.net.since(0) {
		declared := slices.IndexFunc(x.needs.TalksTo, func(d string) bool {
			may, err := hosts.Allow([]string{d})
			return err == nil && may.Check(&url.URL{Scheme: "https", Host: req.URL.Host}) == nil
		})
		if declared >= 0 {
			went[x.needs.TalksTo[declared]] = true
		} else if !slices.Contains([]string{"kubernetes.example.invalid", "10.0.0.1:6443", "github.example.com", "api.example.ghe.com"}, req.URL.Host) { // from a setting
			t.Errorf("it sends to %s, and that isn't in needs", req.URL.Host)
		}
	}
	for _, d := range x.needs.TalksTo {
		if went[d] == slices.Contains(x.others, d) {
			t.Errorf("%s is in needs, and that it is asked is %v", d, went[d])
		}
	}
}

// A snapshot of a stranger can have any address, and an answer can name any. The
// login goes to neither.
func TestPlaceUndeclared(t *testing.T) {
	binary := placed(t)
	for what, c := range map[string]struct{ base, to, says string }{
		"the address of a member":      {base: "https://elsewhere.example.invalid", says: "elsewhere.example.invalid is a host that this provider doesn't declare"},
		"an address without https":     {base: "http://api.datadoghq.com", says: "only with https"},
		"a redirect":                   {to: "https://elsewhere.example.invalid/api/v1/monitor", says: "another host than the API"},
		"a redirect to a declared one": {to: "https://api.us5.datadoghq.com/api/v1/monitor", says: "another host than the API"},
		"a redirect without https":     {to: "http://api.datadoghq.com/api/v1/monitor", says: "another host than the API"},
	} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			x := openPlace(t, "datadog")
			if c.base != "" {
				snap, err := snapshot.LoadSplit(x.dir)
				if err != nil {
					t.Fatal(err)
				}
				snap.Members[x.member].BaseURL = c.base
				if err := snapshot.SaveSplit(x.dir, snap); err != nil {
					t.Fatal(err)
				}
			}
			if c.to != "" {
				x.net.answer = http.RedirectHandler(c.to, http.StatusTemporaryRedirect)
			}
			r, stop := x.start(t, binary, nil)
			defer stop()
			_, err := r.create(false)
			if err == nil || !strings.Contains(err.Error(), c.says) || !strings.Contains(err.Error(), "Nothing was sent there") || strings.Contains(err.Error(), "made-up") {
				t.Errorf("it says %v", err)
			}
			says := new(refusal)
			if errors.As(err, &says); says.unsent != (c.to == "") {
				t.Errorf("it says that nothing was sent: %v. %v", says.unsent, err)
			}
			for _, req := range x.net.since(0) {
				if c.to == "" || req.URL.Host != "api.datadoghq.com" || req.URL.Scheme != "https" {
					t.Errorf("%s %s left, with %q", req.Method, req.URL, req.Header.Get("DD-API-KEY"))
				}
			}
		})
	}
}
