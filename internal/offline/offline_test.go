//go:build linux

package offline

import (
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"testing"
	"time"
)

func TestMain(m *testing.M) { Main(m) }

func TestServe(t *testing.T) {
	said := func(what string) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, what) })
	}
	Need(t)
	client := &http.Client{Timeout: 3 * time.Second}
	Serve(t, "sts.amazonaws.com", said("sts"))
	Serve(t, "http://169.254.169.254", said("a machine"))
	for at, want := range map[string]string{"https://sts.amazonaws.com/": "sts", "http://169.254.169.254/latest": "a machine"} {
		resp, err := client.Get(at)
		if err != nil {
			t.Fatal(err)
		}
		if got, _ := io.ReadAll(resp.Body); string(got) != want {
			t.Errorf("%s is %q", at, got)
		}
		resp.Body.Close()
	}
	if tried := Tried(); len(tried) > 0 {
		t.Errorf("somebody stands in for %v", tried)
	}
}

// What nobody stands in for doesn't get out, and is seen: a name, an address, and
// any port.
func TestTried(t *testing.T) {
	Need(t)
	client := &http.Client{Timeout: 3 * time.Second}
	for _, at := range []string{"https://example.com/", "http://169.254.169.254/", "https://192.0.2.7/"} {
		if resp, err := client.Get(at); err == nil {
			resp.Body.Close()
			if resp.StatusCode != http.StatusMisdirectedRequest {
				t.Errorf("%s said %s", at, resp.Status)
			}
		}
	}
	if _, err := net.DialTimeout("tcp", "192.0.2.7:6443", time.Second); err == nil {
		t.Error("something is at 192.0.2.7:6443")
	}
	if c, err := net.Dial("udp", "192.0.2.7:123"); err == nil {
		c.Write([]byte("what time is it"))
		c.Close()
	}
	want := []string{"the name example.com", "169.254.169.254:80", "192.0.2.7:443", "192.0.2.7:6443", "192.0.2.7:123"}
	var got []string
	for range 100 {
		if got = append(got, Tried()...); len(slices.Compact(slices.Sorted(slices.Values(got)))) >= len(want) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond) // the watcher and the server can both have seen it
	got = append(got, Tried()...)
	slices.Sort(got)
	got = slices.Compact(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("it saw %q, and it was to see %q", got, want)
	}
}

func TestNoLoginOfThisMachine(t *testing.T) {
	Need(t)
	for _, name := range []string{"AWS_PROFILE", "GH_TOKEN", "GITHUB_TOKEN", "KUBECONFIG", "GOOGLE_APPLICATION_CREDENTIALS", "HTTPS_PROXY"} {
		if v, ok := os.LookupEnv(name); ok {
			t.Errorf("%s is set, with %d characters", name, len(v))
		}
	}
	for _, name := range programs {
		if at, err := exec.LookPath(name); err == nil {
			t.Errorf("%s of this machine is there, at %s", name, at)
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	if all, err := os.ReadDir(home); err != nil || len(all) > 0 {
		t.Errorf("the home has %d files, %v", len(all), err)
	}
}
