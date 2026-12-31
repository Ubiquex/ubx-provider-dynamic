package auth

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"crypto/tls"

	"github.com/ubiquex/ubx-provider-dynamic/internal/offline"
	"github.com/ubiquex/ubx-provider-dynamic/internal/restexec"
)

// cluster is the API server of a cluster, with a certificate that nobody but its
// kubeconfig knows.
type cluster struct {
	*httptest.Server
	ca  string // base64
	got []*http.Request
}

func newCluster(t *testing.T) *cluster {
	t.Helper()
	c := &cluster{}
	c.Server = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		c.got = append(c.got, req)
		fmt.Fprint(w, `{}`)
	}))
	c.TLS = &tls.Config{ClientAuth: tls.RequestClientCert}
	c.StartTLS()
	t.Cleanup(c.Close)
	c.ca = base64.StdEncoding.EncodeToString(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: c.Certificate().Raw}))
	return c
}

// ask is a request of a provider to a cluster.
func (w *world) ask(server string) error {
	w.Helper()
	built, err := Build("kubernetes", nil)
	if err != nil {
		w.Fatal(err)
	}
	c := restexec.NewClient("{server}", built)
	c.Hosts, c.Retry = declared(w.T), restexec.RetryPolicy{MaxAttempts: 1}
	if c, err = c.For(valuesOf(w.T, "kubernetes", map[string]string{"server": server})); err != nil {
		return err
	}
	_, _, _, err = c.Do(context.Background(), "GET", "/api", nil)
	return err
}

func kubeconfigOf(server, ca, user string) string {
	if ca != "" {
		ca = "certificate-authority-data: " + ca
	}
	return fmt.Sprintf(`apiVersion: v1
kind: Config
current-context: another
contexts:
- {name: another, context: {cluster: another, user: another}}
- {name: this, context: {cluster: this, user: me, namespace: x}}
clusters:
- {name: another, cluster: {server: "https://another.example.com"}}
- name: this
  cluster:
    server: %s
    %s
users:
- {name: another, user: {token: of-another}}
- name: me
  user:
    %s
`, server, ca, user)
}

func TestKubernetes(t *testing.T) {
	cert, key := aKey(t)
	for name, x := range map[string]struct {
		user    string // of the kubeconfig
		prepare func(*world)
		header  map[string]string
		cert    bool // the cluster sees the certificate of the user
	}{
		"a token":         {user: "token: made-up", header: map[string]string{"Authorization": "Bearer made-up"}},
		"a file":          {user: "tokenFile: the-token", prepare: func(w *world) { w.file(".kube/the-token", "from-a-file\n") }, header: map[string]string{"Authorization": "Bearer from-a-file"}},
		"a certificate":   {user: "client-certificate-data: " + base64.StdEncoding.EncodeToString([]byte(cert)) + "\n    client-key-data: " + base64.StdEncoding.EncodeToString([]byte(key)), cert: true},
		"another account": {user: "token: made-up\n    as: somebody\n    as-groups: [a, b]", header: map[string]string{"Authorization": "Bearer made-up", "Impersonate-User": "somebody", "Impersonate-Group": "a,b"}},
		"a program": {user: "exec: {apiVersion: client.authentication.k8s.io/v1, command: a-plugin, args: [get-token, --cluster, x], env: [{name: MADE_UP, value: of-the-kubeconfig}], provideClusterInfo: true, interactiveMode: IfAvailable}",
			header: map[string]string{"Authorization": "Bearer from-a-program"}, prepare: func(w *world) {
				w.program("a-plugin", `[ "$*" = "get-token --cluster x" ] || exit 1
[ "$MADE_UP" = of-the-kubeconfig ] || exit 2
echo "$KUBERNETES_EXEC_INFO" | grep -q '"certificate-authority-data"' || exit 3
echo '{"apiVersion": "client.authentication.k8s.io/v1", "kind": "ExecCredential", "status": {"token": "from-a-program", "expirationTimestamp": "`+time.Now().Add(time.Hour).UTC().Format(time.RFC3339)+`"}}'`)
			}},
		"a program with a certificate": {user: "exec: {apiVersion: client.authentication.k8s.io/v1beta1, command: ./a-plugin}", cert: true, prepare: func(w *world) {
			raw, _ := json.Marshal(map[string]any{"status": map[string]string{"clientCertificateData": cert, "clientKeyData": key}})
			w.file(".kube/answer", string(raw))
			w.file(".kube/a-plugin", "#!/bin/sh\ncat "+filepath.Join(w.home, ".kube/answer"))
		}},
	} {
		t.Run(name, func(t *testing.T) {
			w, c := newWorld(t), newCluster(t)
			w.file(".kube/config", kubeconfigOf(c.URL, c.ca, x.user))
			if x.prepare != nil {
				x.prepare(w)
			}
			if err := w.ask(c.URL); err != nil {
				t.Fatal(err)
			}
			if len(c.got) != 1 {
				t.Fatalf("the cluster was asked %d times", len(c.got))
			}
			for name, want := range x.header {
				if got := strings.Join(c.got[0].Header.Values(name), ","); got != want {
					t.Errorf("%s is %q and not %q", name, got, want)
				}
			}
			if got := len(c.got[0].TLS.PeerCertificates) > 0; got != x.cert {
				t.Errorf("the user showed a certificate: %v", got)
			}
		})
	}
}

// In a cluster it is the service account, if the settings name that cluster.
func TestKubernetesInACluster(t *testing.T) {
	w, c := newWorld(t), newCluster(t)
	had := serviceAccount
	defer func() { serviceAccount = had }()
	serviceAccount = filepath.Dir(w.file("account/token", "of-the-account"))
	raw, _ := base64.StdEncoding.DecodeString(c.ca)
	w.file("account/ca.crt", string(raw))
	host, port, _ := strings.Cut(strings.TrimPrefix(c.URL, "https://"), ":")
	w.env(map[string]string{"KUBERNETES_SERVICE_HOST": host, "KUBERNETES_SERVICE_PORT": port})
	if err := w.ask(c.URL); err != nil {
		t.Fatal(err)
	}
	if got := c.got[0].Header.Get("Authorization"); got != "Bearer of-the-account" {
		t.Errorf("the login is %q", got)
	}
	if err := w.ask("https://another.example.com"); err == nil || !strings.Contains(err.Error(), "no context in") {
		t.Errorf("another cluster got the account: %v", err)
	}
}

// Who answers with a certificate that the kubeconfig doesn't know gets no request,
// also if the kubeconfig says that nobody looks at it.
func TestKubernetesLooksAtTheCertificate(t *testing.T) {
	w, c := newWorld(t), newCluster(t)
	_, other := w, newCluster(t)
	other.ca = base64.StdEncoding.EncodeToString(offline.CA())
	for name, config := range map[string]string{
		"skip":       strings.Replace(kubeconfigOf(c.URL, "", "token: made-up"), "server: "+c.URL, "server: "+c.URL+"\n    insecure-skip-tls-verify: true", 1),
		"none":       kubeconfigOf(c.URL, "", "token: made-up"),
		"another CA": kubeconfigOf(c.URL, other.ca, "token: made-up"),
	} {
		w.file(".kube/config", config)
		err := w.ask(c.URL)
		if err == nil || !strings.Contains(err.Error(), "certificate") || strings.Contains(err.Error(), "made-up") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if len(c.got) > 0 {
		t.Errorf("the login was sent %d times", len(c.got))
	}
	// kind and minikube have a certificate of their own in the kubeconfig, for an
	// address of this machine.
	w.file(".kube/config", kubeconfigOf(c.URL, c.ca, "token: made-up"))
	if err := w.ask(c.URL); err != nil {
		t.Error(err)
	}
	// One that is for another name can say so.
	named := strings.Replace(c.URL, "127.0.0.1", "127.0.0.2", 1)
	w.file(".kube/config", strings.Replace(kubeconfigOf(named, c.ca, "token: made-up"), "server: "+named, "server: "+named+"\n    tls-server-name: example.com", 1))
	if err := w.ask(named); err == nil || strings.Contains(err.Error(), "certificate") {
		t.Errorf("with a name of its own: %v", err) // nobody listens there, and that is all
	}
}

func TestKubeconfigRefusals(t *testing.T) {
	const server = "https://k8s.example.com:6443"
	for name, x := range map[string]struct{ config, says string }{
		"no file":        {"", "no context in"},
		"nonsense":       {"a: [", "can't be read as a kubeconfig"},
		"no user":        {strings.Replace(kubeconfigOf(server, "", "token: x"), "- name: me", "- name: you", 1), `has the user "me"`},
		"no login":       {kubeconfigOf(server, "", "{}"), "has no token"},
		"auth-provider":  {kubeconfigOf(server, "", "auth-provider: {name: oidc}"), "auth-provider"},
		"a password":     {kubeconfigOf(server, "", "username: a\n    password: made-up"), "a name and a password"},
		"no such file":   {kubeconfigOf(server, "", "tokenFile: none"), "can't be read"},
		"asks somebody":  {kubeconfigOf(server, "", "exec: {apiVersion: client.authentication.k8s.io/v1, command: x, interactiveMode: Always}"), "ask a person"},
		"no program":     {kubeconfigOf(server, "", "exec: {apiVersion: client.authentication.k8s.io/v1, command: a-plugin-that-isnt-there}"), "there is no program"},
		"an old program": {kubeconfigOf(server, "", "exec: {apiVersion: client.authentication.k8s.io/v1alpha1, command: x}"), "v1 and v1beta1"},
		"two users":      {strings.Replace(kubeconfigOf(server, "", "token: x"), "contexts:", "contexts:\n- {name: that, context: {cluster: this, user: another}}", 1), "the contexts that, this are all for"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			if x.config != "" {
				w.file(".kube/config", x.config)
			}
			if err := w.ask(server); err == nil || !strings.Contains(err.Error(), x.says) || strings.Contains(err.Error(), "made-up") {
				t.Errorf("it says %v", err)
			}
		})
	}
}

// KUBECONFIG can have more files, and the first one with a name wins.
func TestKubeconfigFiles(t *testing.T) {
	w, c := newWorld(t), newCluster(t)
	first := w.file("first", strings.Replace(kubeconfigOf(c.URL, c.ca, "token: first"), "current-context: another", "current-context: this", 1))
	second := w.file("second", kubeconfigOf(c.URL, "", "token: second"))
	w.Setenv("KUBECONFIG", strings.Join([]string{filepath.Join(w.home, "none"), first, second}, string(os.PathListSeparator)))
	if err := w.ask(c.URL); err != nil {
		t.Fatal(err)
	}
	if got := c.got[0].Header.Get("Authorization"); got != "Bearer first" {
		t.Errorf("the login is %q", got)
	}
}

// kubectl proxy is in this machine and has the login itself.
func TestKubectlProxy(t *testing.T) {
	w := newWorld(t)
	var got []*http.Request
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) { got = append(got, req); fmt.Fprint(rw, `{}`) }))
	defer srv.Close()
	if err := w.ask(srv.URL); err != nil || len(got) != 1 || got[0].Header.Get("Authorization") != "" {
		t.Errorf("%v, %d requests", err, len(got))
	}
}
