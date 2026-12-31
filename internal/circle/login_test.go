package circle

import (
	"errors"
	"net/http"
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
