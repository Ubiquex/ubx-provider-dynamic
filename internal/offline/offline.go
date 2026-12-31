// Package offline runs tests where no address outside this machine can be reached,
// and makes them fail if something tries. It is for every test with a login in it,
// also a made-up one: a mistake in such a test would send it somewhere.
//
// A test binary starts itself again in a network of its own, in which every address
// there is belongs to this machine. So 169.254.169.254 or sts.amazonaws.com can be
// a stand-in at its real address (Serve), and what nobody stands in for is written
// down.
package offline

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

const inside = "UBX_TEST_OFFLINE"

// Main is for TestMain of a package whose tests have a login. Where it can't make
// such a network, the tests that Need it are skipped, and in CI they fail.
func Main(m *testing.M) {
	if os.Getenv(inside) == "" {
		if code, ok := again(); ok {
			os.Exit(code)
		}
		os.Exit(m.Run())
	}
	home, err := os.MkdirTemp("", "home-")
	if err == nil {
		err = begin()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "offline:", err)
		os.Exit(1)
	}
	forget(home)
	if err := os.WriteFile(home+".pem", caPEM, 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "offline:", err)
		os.Exit(1)
	}
	os.Setenv("SSL_CERT_FILE", home+".pem") // before anybody looks for the ones of the machine
	code := m.Run()
	os.Remove(home + ".pem")
	os.RemoveAll(home)
	if tried := Tried(); len(tried) > 0 {
		fmt.Fprintf(os.Stderr, "offline: the tests tried to reach something outside, and nobody stands in for it: %s\n", strings.Join(tried, ", "))
		code = 1
	}
	os.Exit(code)
}

// Need skips a test that isn't in such a network, or fails it in CI.
func Need(t *testing.T) {
	t.Helper()
	switch {
	case os.Getenv(inside) != "":
	case os.Getenv("CI") != "":
		t.Fatalf("this test has a login and runs only in a network of its own: %v", why)
	default:
		t.Skipf("this test has a login and runs only in a network of its own: %v", why)
	}
}

// programs have or give a login of this machine. A test that wants one makes its own.
var programs = []string{"az", "gh", "gcloud", "aws", "kubectl", "kubelogin", "gke-gcloud-auth-plugin", "aws-iam-authenticator", "doctl"}

// why there is no such network.
var why error

// forget takes the logins of this machine away from the tests: the variables, and
// the home with its files.
func forget(home string) {
	goes := []string{"GOPATH", "GOMODCACHE", "GOCACHE"}
	for _, name := range goes { // these are below the real home, and a test builds
		if os.Getenv(name) == "" {
			if v := goEnv(name); v != "" {
				os.Setenv(name, v)
			}
		}
	}
	for _, set := range os.Environ() {
		name, _, _ := strings.Cut(set, "=")
		for _, begins := range []string{"AWS_", "AZURE_", "ARM_", "MSI_", "IDENTITY_", "GOOGLE_", "GCE_", "CLOUDSDK_", "GITHUB_", "GH_", "KUBE", "CLOUDFLARE_", "DD_", "DATADOG_", "DIGITALOCEAN_", "XDG_",
			"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY", "SSL_CERT_", "ACTIONS_"} {
			if strings.HasPrefix(strings.ToUpper(name), begins) {
				os.Unsetenv(name)
			}
		}
	}
	os.Setenv("HOME", home)
	os.Setenv("GOPROXY", "off")
	os.Setenv("GOTOOLCHAIN", "local")
}
