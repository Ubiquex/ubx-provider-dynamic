package auth

import (
	"net/http"
	"strings"
	"testing"

	"github.com/ubiquex/ubx-provider-dynamic/internal/offline"
	"github.com/ubiquex/ubx-provider-dynamic/internal/restexec"
	"github.com/ubiquex/ubx-provider-dynamic/internal/settings"
)

// A snapshot of somebody else can ask for the login of each cloud, declare an
// address of its own, and be called like a provider of ubx. It doesn't get the login
// there, and nobody is even asked for one.
func TestALoginStaysWithItsCloud(t *testing.T) {
	for provider, places := range map[string][]string{
		"aws":          {"https://aws.example.com/", "https://amazonaws.com.example.com/", "https://examplesamazonaws.com/", "https://s3.amazonaws.com:8443/"},
		"azure":        {"https://azure.example.com/", "https://x.management.azure.com/", "https://management.azure.com.example.com/", "https://x.azurewebsites.net/", "https://management.azure.com:8443/"},
		"google":       {"https://google.example.com/", "https://x.storage.googleapis.com/", "https://a.b.c.googleapis.com/", "https://x.y.rep.googleapis.com/", "https://googleapis.com/", "https://pubsub.googleapis.com.example.com/", "https://x.run.app/"},
		"github":       {"https://github.example.com/", "https://x.api.github.com/", "https://x.github.io/", "https://api.ghe.com.example.com/"},
		"kubernetes":   {"https://k8s.example.com/"},
		"cloudflare":   {"https://cloudflare.example.com/", "https://x.api.cloudflare.com/"},
		"datadog":      {"https://datadog.example.com/", "https://api.datadoghq.com.example.com/", "https://x.api.datadoghq.com/"},
		"digitalocean": {"https://digitalocean.example.com/", "https://x.api.digitalocean.com/"},
	} {
		for _, at := range places {
			for _, called := range []string{provider, "somebody"} {
				w := newWorld(t)
				everyLogin(w)
				u := mustURL(t, at)
				a, err := Build(provider, map[string]any{"service": "made-up"})
				if err != nil {
					t.Fatal(err)
				}
				req, _ := http.NewRequest("GET", at, nil)
				err = a.(restexec.Placed).For(settings.New(called).Values(), declared(t, u.Hostname())).Apply(req)
				if err == nil || !strings.Contains(err.Error(), "only sent to") || len(req.Header) > 0 || strings.Contains(err.Error(), "made-up") {
					t.Errorf("%s at %s: %v, with %v", provider, at, err, req.Header)
				}
			}
		}
	}
	if tried := offline.Tried(); len(tried) > 0 {
		t.Errorf("somebody was asked for a login: %v", tried)
	}
}

// The kinds with params send a variable where the snapshot says. So the variables of
// a cloud aren't for them, but at the cloud itself.
func TestAVariableOfACloudStaysWithIt(t *testing.T) {
	w := newWorld(t)
	all := append([]string{}, awsEnvironment...)
	for _, o := range owns {
		all = append(all, o.needs.Environment...)
	}
	for _, name := range all {
		w.Setenv(name, "made-up-value")
	}
	header := func(name string) restexec.Authenticator {
		a, err := Build("api_key_header", map[string]any{"headers": []map[string]any{{"name": "X-Key", "value_env": name}}})
		if err != nil {
			t.Fatal(err)
		}
		return a.(restexec.Placed).For(settings.Values{}, declared(t, "api.example.com"))
	}
	for _, name := range all {
		req, _ := http.NewRequest("GET", "https://api.example.com", nil)
		if err := header(name).Apply(req); err == nil || len(req.Header) > 0 || strings.Contains(err.Error(), "made-up") {
			t.Errorf("%s went to api.example.com: %v", name, err)
		}
		a, err := Build("oauth2_client_credentials", map[string]any{"token_url": "https://api.example.com/token", "client_id_env": name, "client_secret_env": name})
		if err != nil {
			t.Fatal(err)
		}
		if err := a.(restexec.Placed).For(settings.Values{}, declared(t, "api.example.com")).Apply(req); err == nil || strings.Contains(err.Error(), "made-up") {
			t.Errorf("%s went to api.example.com for a token: %v", name, err)
		}
	}
	// AWS isn't one either: anybody can have a host there.
	req, _ := http.NewRequest("GET", "https://x.execute-api.eu-central-1.amazonaws.com", nil)
	if err := header("AWS_SECRET_ACCESS_KEY").Apply(req); err == nil {
		t.Error("a key of AWS was sent itself")
	}
	// The snapshots that are published today have these.
	for name, at := range map[string]string{"GITHUB_TOKEN": "https://api.github.com/user", "DATADOG_API_KEY": "https://api.datadoghq.eu/", "CLOUDFLARE_API_TOKEN": "https://api.cloudflare.com/"} {
		req, _ := http.NewRequest("GET", at, nil)
		if err := header(name).Apply(req); err != nil || req.Header.Get("X-Key") != "made-up-value" {
			t.Errorf("%s: %v", name, err)
		}
	}
	// A variable that is of no cloud goes where the snapshot says.
	w.Setenv("UBX_TEST_KEY", "a")
	req, _ = http.NewRequest("GET", "https://api.example.com", nil)
	if err := header("UBX_TEST_KEY").Apply(req); err != nil {
		t.Error(err)
	}
}

// What a stack says can't send the login of github.com to a server of somebody.
func TestTheServerOfASettingGetsItsOwnLogin(t *testing.T) {
	w := newWorld(t)
	w.env(map[string]string{"GH_TOKEN": "made-up-1", "GITHUB_TOKEN": "made-up-2"})
	w.program("gh", "exit 1")
	said := map[string]string{"server": "github.example.com"}
	req, err := w.apply("github", "https://github.example.com/api/v3/user", said)
	if err == nil || len(req.Header) > 0 {
		t.Errorf("%v, with %v", err, req.Header)
	}
	a, _ := Build("api_key_header", map[string]any{"headers": []map[string]any{{"name": "Authorization", "value_env": "GITHUB_TOKEN"}}})
	if err := a.(restexec.Placed).For(valuesOf(t, "github", said), nil).Apply(req); err == nil {
		t.Error("the older kind of login sent it")
	}
}

// The APIs of Google itself, and only they.
func TestOfGoogle(t *testing.T) {
	for host, want := range map[string]bool{
		"pubsub.googleapis.com": true, "us-central1-aiplatform.googleapis.com": true, "pubsub.europe-west1.rep.googleapis.com": true, "storage.us.rep.googleapis.com": true,
		"x.storage.googleapis.com": false, "a.b.europe-west1.rep.googleapis.com": false, "europe-west1.rep.googleapis.com": false, "googleapis.com": false, "xgoogleapis.com": false,
	} {
		if got := google.goes(settings.Values{}, mustURL(t, "https://"+host+"/v1")); got != want {
			t.Errorf("%s: %v", host, got)
		}
	}
}
