package auth

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/oasdiff/yaml"

	"github.com/ubiquex/ubx-provider-dynamic/internal/hosts"
	"github.com/ubiquex/ubx-provider-dynamic/internal/secret"
)

// kubernetes has the login of kubectl for the cluster that a stack names, whatever
// context is the current one, and in a cluster the one of its service account.
//
// client-go does this too, and would make the program a sixth larger. What a
// kubeconfig can have is here, or refused: something that is left out in silence
// would be another login than the one of kubectl.
var kubernetes = &own{
	is:    "this Kubernetes cluster",
	do:    "`kubectl config get-contexts` lists the clusters that you have a login for. The tool of a cluster adds one, such as `aws eks update-kubeconfig`, `az aks get-credentials` or `gcloud container clusters get-credentials`",
	needs: Needs{Environment: []string{"KUBECONFIG", "KUBERNETES_SERVICE_HOST", "KUBERNETES_SERVICE_PORT"}},
	goes:  atServer, to: "the server of the settings",
	find: findKubernetes,
}

// kubeconfig is what counts for a login in
// https://kubernetes.io/docs/reference/config-api/kubeconfig.v1/
type kubeconfig struct {
	Current  string `json:"current-context"`
	Contexts []struct {
		Name    string `json:"name"`
		Context struct {
			Cluster string `json:"cluster"`
			User    string `json:"user"`
		} `json:"context"`
	} `json:"contexts"`
	Clusters []struct {
		Name    string      `json:"name"`
		Cluster kubeCluster `json:"cluster"`
	} `json:"clusters"`
	Users []struct {
		Name string   `json:"name"`
		User kubeUser `json:"user"`
	} `json:"users"`
}

type kubeCluster struct {
	Server     string `json:"server"`
	ServerName string `json:"tls-server-name"`
	CA         []byte `json:"certificate-authority-data"`
	CAFile     string `json:"certificate-authority"`
	ProxyURL   string `json:"proxy-url"`
}

type kubeUser struct {
	Token     string              `json:"token"`
	TokenFile string              `json:"tokenFile"`
	Cert      []byte              `json:"client-certificate-data"`
	CertFile  string              `json:"client-certificate"`
	Key       []byte              `json:"client-key-data"`
	KeyFile   string              `json:"client-key"`
	Username  string              `json:"username"`
	Provider  any                 `json:"auth-provider"`
	Exec      *kubeExec           `json:"exec"`
	As        string              `json:"as"`
	AsUID     string              `json:"as-uid"`
	AsGroups  []string            `json:"as-groups"`
	AsExtra   map[string][]string `json:"as-user-extra"`
}

type kubeExec struct {
	Version string   `json:"apiVersion"`
	Command string   `json:"command"`
	Args    []string `json:"args"`
	Env     []struct {
		Name  string `json:"name"`
		Value string `json:"value"`
	} `json:"env"`
	Mode string `json:"interactiveMode"`
	Info bool   `json:"provideClusterInfo"`
	dir  string
}

// serviceAccount is where a container in a cluster has its login.
var serviceAccount = "/var/run/secrets/kubernetes.io/serviceaccount"

func findKubernetes(ctx context.Context, l *login) (*pass, error) {
	server, err := url.Parse(l.v.Get("server"))
	if err != nil {
		return nil, err
	}
	if server.Scheme == "http" {
		return &pass{header: http.Header{}}, nil // `kubectl proxy` in this machine, which has the login
	}
	config, files, err := readKubeconfig()
	if err != nil {
		return nil, err
	}
	cluster, user, err := config.at(server)
	if err != nil {
		return nil, err
	}
	if cluster != nil {
		return kubePass(ctx, server, cluster, user)
	}
	host, port := os.Getenv("KUBERNETES_SERVICE_HOST"), cmp.Or(os.Getenv("KUBERNETES_SERVICE_PORT"), "443")
	inside := host != "" && (strings.EqualFold(server.Hostname(), host) && hosts.Port(server) == port ||
		slices.Contains([]string{"kubernetes.default.svc", "kubernetes.default.svc.cluster.local"}, server.Hostname()))
	if inside {
		cluster := &kubeCluster{CAFile: filepath.Join(serviceAccount, "ca.crt")}
		return kubePass(ctx, server, cluster, &kubeUser{TokenFile: filepath.Join(serviceAccount, "token")})
	}
	return nil, problemf("no context in %s has a cluster at %s", strings.Join(files, " or "), server)
}

// readKubeconfig puts the files together as kubectl does: the first one that has a
// name wins, and a path is from the folder of its file.
func readKubeconfig() (*kubeconfig, []string, error) {
	var files []string
	for _, f := range filepath.SplitList(os.Getenv("KUBECONFIG")) {
		if f != "" {
			files = append(files, f)
		}
	}
	if len(files) == 0 {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, nil, problemf("KUBECONFIG and HOME aren't set")
		}
		files = []string{filepath.Join(home, ".kube", "config")}
	}
	all := new(kubeconfig)
	for _, file := range files {
		raw, err := os.ReadFile(file)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		var one kubeconfig
		if err == nil {
			if raw, err = yaml.YAMLToJSON(raw); err == nil {
				err = json.Unmarshal(raw, &one)
			}
		}
		if err != nil {
			return nil, nil, problemf("%s can't be read as a kubeconfig", file)
		}
		dir := filepath.Dir(file)
		from := func(paths ...*string) {
			for _, p := range paths {
				if *p != "" && !filepath.IsAbs(*p) {
					*p = filepath.Join(dir, *p)
				}
			}
		}
		for i := range one.Clusters {
			from(&one.Clusters[i].Cluster.CAFile)
		}
		for i := range one.Users {
			u := &one.Users[i].User
			from(&u.TokenFile, &u.CertFile, &u.KeyFile)
			if u.Exec != nil {
				u.Exec.dir = dir
			}
		}
		all.Current = cmp.Or(all.Current, one.Current)
		all.Contexts = append(all.Contexts, one.Contexts...)
		all.Clusters = append(all.Clusters, one.Clusters...)
		all.Users = append(all.Users, one.Users...)
	}
	return all, files, nil
}

// at is the cluster and the user of the context whose cluster is at an address. If
// there are more, it is the current one. Which of the others is meant nobody knows.
func (c *kubeconfig) at(server *url.URL) (*kubeCluster, *kubeUser, error) {
	type found struct {
		context, user string
		cluster       *kubeCluster
	}
	var all []found
	seen := map[string]bool{}
	for _, ctx := range c.Contexts {
		i := slices.IndexFunc(c.Clusters, func(one struct {
			Name    string      `json:"name"`
			Cluster kubeCluster `json:"cluster"`
		}) bool {
			return one.Name == ctx.Context.Cluster
		})
		if i < 0 || seen[ctx.Name] {
			continue
		}
		seen[ctx.Name] = true
		cluster := &c.Clusters[i].Cluster
		u, err := url.Parse(cluster.Server)
		if err != nil || u.Host == "" || !hosts.Same(u, server) || strings.TrimRight(u.Path, "/") != strings.TrimRight(server.Path, "/") {
			continue
		}
		all = append(all, found{ctx.Name, ctx.Context.User, cluster})
	}
	if len(all) == 0 {
		return nil, nil, nil
	}
	one := all[0]
	if i := slices.IndexFunc(all, func(f found) bool { return f.context == c.Current }); i >= 0 {
		one = all[i]
	} else if slices.ContainsFunc(all, func(f found) bool { return f.user != one.user }) {
		var names []string
		for _, f := range all {
			names = append(names, f.context)
		}
		return nil, nil, problemf("the contexts %s are all for %s, with other users, and none is the current one. Choose with `kubectl config use-context`", strings.Join(names, ", "), server)
	}
	for _, u := range c.Users {
		if u.Name == one.user {
			return one.cluster, &u.User, nil
		}
	}
	return nil, nil, problemf("the context %s has the user %q, and there is none", one.context, one.user)
}

func kubePass(ctx context.Context, server *url.URL, cluster *kubeCluster, user *kubeUser) (*pass, error) {
	switch {
	case user.Provider != nil:
		return nil, problemf("the user in the kubeconfig has an auth-provider, which Kubernetes has taken out in 1.26. It is an exec now")
	case user.Username != "":
		return nil, problemf("the user in the kubeconfig has a name and a password, which Kubernetes doesn't take since 1.19")
	case len(user.AsExtra) > 0:
		return nil, problemf("the user in the kubeconfig has as-user-extra, and that isn't supported here")
	}
	out := &pass{header: http.Header{}}
	token := user.Token
	cert, err := pemOf(user.Cert, user.CertFile)
	if err != nil {
		return nil, err
	}
	key, err := pemOf(user.Key, user.KeyFile)
	if err != nil {
		return nil, err
	}
	if user.TokenFile != "" { // it wins, as in kubectl
		raw, err := os.ReadFile(user.TokenFile)
		if err != nil {
			return nil, problemf("%s can't be read", user.TokenFile)
		}
		token = strings.TrimSpace(string(raw))
		out.until = time.Now().Add(time.Minute) // the cluster writes a new one before the old one ends
	}
	if user.Exec != nil && token == "" && cert == nil {
		if token, cert, key, out.until, err = user.Exec.run(ctx, server, cluster); err != nil {
			return nil, err
		}
	}
	if token == "" && cert == nil {
		return nil, problemf("the user in the kubeconfig has no token, no certificate and no program that gives one")
	}
	if token != "" {
		out.header.Set("Authorization", "Bearer "+token)
	}
	secret.Know(token, string(key))
	knowPassword(cluster.ProxyURL)
	for name, all := range map[string][]string{"Impersonate-User": {user.As}, "Impersonate-Uid": {user.AsUID}, "Impersonate-Group": user.AsGroups} {
		for _, v := range all {
			if v != "" {
				out.header.Add(name, v)
			}
		}
	}

	// A cluster has a certificate that only its kubeconfig knows. What says that it
	// isn't looked at (insecure-skip-tls-verify) doesn't count here: the login would
	// go to whoever answers.
	how := &tls.Config{MinVersion: tls.VersionTLS12, ServerName: cluster.ServerName}
	ca, err := pemOf(cluster.CA, cluster.CAFile)
	if err != nil {
		return nil, err
	}
	if ca != nil {
		how.RootCAs = x509.NewCertPool()
		if !how.RootCAs.AppendCertsFromPEM(ca) {
			return nil, problemf("the certificate-authority of %s isn't a certificate", server)
		}
	}
	if cert != nil {
		pair, err := tls.X509KeyPair(cert, key)
		if err != nil {
			return nil, problemf("the client-certificate for %s and its client-key don't fit together", server)
		}
		how.Certificates = []tls.Certificate{pair}
	}
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.DialContext = (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	t.TLSClientConfig = how
	if cluster.ProxyURL != "" {
		proxy, err := url.Parse(cluster.ProxyURL)
		if err != nil || proxy.Host == "" {
			return nil, problemf("the proxy-url of %s isn't an address", server)
		}
		t.Proxy = http.ProxyURL(proxy)
	}
	out.through, out.by = t, fmt.Sprintf("%s %x", server, sha256.Sum256(bytes.Join([][]byte{ca, cert, key, []byte(cluster.ServerName), []byte(cluster.ProxyURL)}, []byte{0})))
	return out, nil
}

// pemOf is what a kubeconfig has itself or in a file. The first one wins.
func pemOf(data []byte, file string) ([]byte, error) {
	if len(data) > 0 {
		return data, nil
	}
	if file == "" {
		return nil, nil
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		return nil, problemf("%s can't be read", file)
	}
	return raw, nil
}

// hasSecret is that a variable has a login in it, by its name.
var hasSecret = regexp.MustCompile(`(?i)key|token|secret|password`)

// run starts the program that gives a login:
// https://kubernetes.io/docs/reference/access-authn-authz/authentication/#client-go-credential-plugins
func (e *kubeExec) run(ctx context.Context, server *url.URL, cluster *kubeCluster) (token string, cert, key []byte, until time.Time, err error) {
	fail := func(err error) (string, []byte, []byte, time.Time, error) { return "", nil, nil, time.Time{}, err }
	if e.Version != "client.authentication.k8s.io/v1" && e.Version != "client.authentication.k8s.io/v1beta1" {
		return fail(problemf("the program in the kubeconfig has the apiVersion %q, and Kubernetes has v1 and v1beta1 of client.authentication.k8s.io", e.Version))
	}
	if e.Mode == "Always" {
		return fail(problemf("the program in the kubeconfig wants to ask a person something, and there is none here"))
	}
	spec := map[string]any{"interactive": false}
	if e.Info {
		about := map[string]any{"server": server.String()}
		ca, err := pemOf(cluster.CA, cluster.CAFile)
		if err != nil {
			return fail(err)
		}
		if ca != nil {
			about["certificate-authority-data"] = base64.StdEncoding.EncodeToString(ca)
		}
		if cluster.ServerName != "" {
			about["tls-server-name"] = cluster.ServerName
		}
		spec["cluster"] = about
	}
	info, err := json.Marshal(map[string]any{"apiVersion": e.Version, "kind": "ExecCredential", "spec": spec})
	if err != nil {
		return fail(err)
	}
	more := []string{"KUBERNETES_EXEC_INFO=" + string(info)}
	for _, one := range e.Env {
		more = append(more, one.Name+"="+one.Value)
		if hasSecret.MatchString(one.Name) {
			secret.Know(one.Value)
		}
	}
	command := e.Command
	if strings.Contains(command, "/") && !filepath.IsAbs(command) {
		command = filepath.Join(e.dir, command)
	}
	raw, err := run(ctx, "the program "+e.Command+" in the kubeconfig", more, command, e.Args...)
	if err != nil {
		return fail(says(err).with("%s. It has only the variables that this provider has, and those in the kubeconfig"))
	}
	var says struct {
		Status struct {
			Token string    `json:"token"`
			Cert  string    `json:"clientCertificateData"`
			Key   string    `json:"clientKeyData"`
			Until time.Time `json:"expirationTimestamp"`
		} `json:"status"`
	}
	if json.Unmarshal(raw, &says) != nil {
		return fail(problemf("the program %s in the kubeconfig gives an answer that isn't an ExecCredential", e.Command))
	}
	s := says.Status
	if s.Cert != "" {
		cert, key = []byte(s.Cert), []byte(s.Key)
	}
	return s.Token, cert, key, s.Until, nil
}
