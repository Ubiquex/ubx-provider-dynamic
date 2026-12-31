package circle

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/ubiquex/ubx-provider-dynamic/internal/offline"
	"github.com/ubiquex/ubx-provider-dynamic/internal/published"
	"github.com/ubiquex/ubx-provider-dynamic/internal/snapshot"
)

// noCloud is that this machine isn't one of a cloud, and has no login of its own.
func noCloud(t *testing.T) {
	t.Helper()
	offline.Need(t)
	offline.Serve(t, "http://169.254.169.254", http.NotFoundHandler())
}

// Without a login a provider starts, gives its schema and answers a plan. The change
// is what needs one, and nothing is sent then: here the environment has nothing at
// all in it, also no proxy, so a request would be seen by internal/offline.
func TestPlaceWithoutALogin(t *testing.T) {
	binary := placed(t)
	noCloud(t)
	do := map[string]string{
		"aws": "aws sso login", "azure": "az login", "google": "gcloud auth application-default login", "github": "gh auth login",
		"kubernetes": "kubectl config get-contexts", "cloudflare": "Set CLOUDFLARE_API_TOKEN", "datadog": "Set DD_API_KEY", "digitalocean": "Set DIGITALOCEAN_TOKEN",
	}
	t.Run("all", func(t *testing.T) {
		for _, one := range published.All() {
			t.Run(one.Name, func(t *testing.T) {
				t.Parallel()
				x := openPlace(t, one.Name)
				x.env, x.bare = nil, true
				r, stop := x.start(t, binary, Said[one.Name])
				defer stop()
				if len(r.schema.attributes) == 0 {
					t.Error("it has no schema")
				}
				_, err := r.create(false)
				says := new(refusal)
				if !errors.As(err, &says) || !says.unsent || !strings.Contains(says.text, "no login for") || !strings.Contains(says.text, do[one.Name]) {
					t.Errorf("a create says %v", err)
				}
				written, _ := r.write(r.in)
				plan, err := planned(r.schema, written)
				if err != nil {
					t.Fatal(err)
				}
				nothing := tftypes.NewValue(r.schema.object, nil)
				for what, states := range map[string][2]tftypes.Value{"create": {nothing, plan}, "change": {plan, plan}, "delete": {plan, nothing}} {
					if _, err := r.p.replaces(r.ctx, x.typeName, states[0], states[1]); err != nil {
						t.Errorf("a plan of a %s says %v", what, err)
					}
				}
				if got := x.net.since(0); len(got) > 0 {
					t.Errorf("it asked for %s", got[0].URL)
				}
			})
		}
	})
}

// A snapshot of somebody else asks for the login of each cloud, and has an address
// of its own that it declares. The login is there, and doesn't go.
func TestPlaceOfSomebodyElse(t *testing.T) {
	binary := placed(t)
	noCloud(t)
	const theirs = "https://api.example.com"
	t.Run("all", func(t *testing.T) {
		for _, one := range published.All() {
			t.Run(one.Name, func(t *testing.T) {
				t.Parallel()
				x := openPlace(t, one.Name)
				snap, err := snapshot.LoadSplit(x.dir)
				if err != nil {
					t.Fatal(err)
				}
				snap.Members[x.member].BaseURL = theirs
				snap.Needs.TalksTo = append(snap.Needs.TalksTo, "api.example.com")
				if err := snapshot.SaveSplit(x.dir, snap); err != nil {
					t.Fatal(err)
				}
				r, stop := x.start(t, binary, Said[one.Name])
				defer stop()
				_, err = r.create(false)
				says := new(refusal)
				if !errors.As(err, &says) || !says.unsent || !strings.Contains(says.text, "only sent to") || strings.Contains(says.text, "made-up") {
					t.Errorf("a create says %v", err)
				}
				for _, req := range x.net.since(0) {
					t.Errorf("%s got %s", req.URL.Host, req.Method)
				}
			})
		}
	})
}

// The login is for another account than the one that the settings name. Nothing is
// read or changed: beside the login itself, nobody got a request but who says whose
// it is.
func TestPlaceOfAnotherAccount(t *testing.T) {
	binary := placed(t)
	const mine, theirs = "22222222-2222-2222-2222-222222222222", "33333333-3333-3333-3333-333333333333"
	for name, c := range map[string]struct {
		setting, mine, theirs string
		asks                  []string
	}{
		"aws":          {"account_id", "111111111111", "222222222222", []string{"sts.eu-central-1.amazonaws.com/"}},
		"azure":        {"tenant_id", mine, theirs, []string{"login.microsoftonline.com/" + aTenant + "/v2.0/.well-known/openid-configuration", "login.microsoftonline.com/" + aTenant + "/oauth2/v2.0/token"}},
		"digitalocean": {"team_uuid", mine, theirs, []string{"api.digitalocean.com/v2/account"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			x := openPlace(t, name)
			inner := x.net.answer
			x.net.answer = http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				raw, _ := io.ReadAll(req.Body)
				req.Body = io.NopCloser(bytes.NewReader(raw))
				switch {
				case strings.Contains(string(raw), "GetCallerIdentity"):
					fmt.Fprintf(w, `<GetCallerIdentityResponse><GetCallerIdentityResult><Account>%s</Account></GetCallerIdentityResult></GetCallerIdentityResponse>`, c.theirs)
				case strings.HasSuffix(req.URL.Path, "/oauth2/v2.0/token"):
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprintf(w, `{"access_token": "a.%s.b", "token_type": "Bearer", "expires_in": 3600}`, base64.RawURLEncoding.EncodeToString([]byte(`{"tid": "`+c.theirs+`"}`)))
				case req.URL.Path == "/v2/account":
					fmt.Fprintf(w, `{"account": {"team": {"uuid": %q}}}`, c.theirs)
				default:
					inner.ServeHTTP(w, req)
				}
			})
			said := maps.Clone(Said[name])
			if said == nil {
				said = map[string]string{}
			}
			said[c.setting] = c.mine
			r, stop := x.start(t, binary, said)
			defer stop()
			_, err := r.create(false)
			says := new(refusal)
			if !errors.As(err, &says) || !says.unsent || !strings.Contains(says.text, c.mine) || !strings.Contains(says.text, c.theirs) || !strings.Contains(says.text, "No request was sent with it") {
				t.Errorf("a create says %v", err)
			}
			written, _ := r.write(r.in)
			state, err := planned(r.schema, written)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := r.p.read(r.ctx, x.typeName, state); err == nil {
				t.Error("it reads there")
			}
			if len(x.net.since(0)) == 0 {
				t.Error("nobody was asked whose login it is")
			}
			for _, req := range x.net.since(0) {
				if at := req.URL.Host + req.URL.Path; !slices.Contains(c.asks, at) {
					t.Errorf("%s got %s", at, req.Method)
				}
			}
		})
	}
}
