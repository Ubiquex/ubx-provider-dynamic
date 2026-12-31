package auth

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/ubiquex/ubx-provider-dynamic/internal/offline"
	"github.com/ubiquex/ubx-provider-dynamic/internal/restexec"
)

const (
	mine, theirs = "22222222-2222-2222-2222-222222222222", "33333333-3333-3333-3333-333333333333"
)

func tokenOf(tenant string) string {
	part := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	return part(`{"alg": "RS256"}`) + "." + part(`{"tid": "`+tenant+`", "aud": "https://management.azure.com/"}`) + "." + part("made-up-signature")
}

func identity(account string) string {
	return fmt.Sprintf(`<GetCallerIdentityResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><GetCallerIdentityResult><Arn>arn:aws:iam::%s:user/a</Arn><UserId>a</UserId><Account>%[1]s</Account></GetCallerIdentityResult></GetCallerIdentityResponse>`, account)
}

func TestTheAccountIsCompared(t *testing.T) {
	aws := func(answer func(*http.Request, string) (int, string)) func(*world) {
		return func(w *world) {
			w.env(map[string]string{"AWS_ACCESS_KEY_ID": "AKIAMADEUP", "AWS_SECRET_ACCESS_KEY": "made-up"})
			w.answers("sts.eu-central-1.amazonaws.com", func(req *http.Request, body string) (int, string) {
				if q, _ := url.ParseQuery(body); q.Get("Action") != "GetCallerIdentity" || !strings.Contains(req.Header.Get("Authorization"), "AKIAMADEUP/") || !strings.Contains(req.Header.Get("Authorization"), "/eu-central-1/sts/aws4_request") {
					w.Errorf("AWS is asked %s with %v", body, req.Header)
				}
				return answer(req, body)
			})
		}
	}
	always := func(status int, text string) func(*http.Request, string) (int, string) {
		return func(*http.Request, string) (int, string) { return status, text }
	}
	azure := func(tenant string) func(*world) {
		return func(w *world) {
			w.env(map[string]string{"AZURE_TENANT_ID": tenant, "AZURE_CLIENT_ID": "made-up-id", "AZURE_CLIENT_SECRET": "made-up-secret"})
			w.gives(entra, tokenOf(tenant), "/"+tenant+"/")
		}
	}
	cli := func(script string) func(*world) {
		return func(w *world) {
			w.nowhere()
			w.program("az", "say() { echo \"{\\\"accessToken\\\": \\\"$1\\\", \\\"expires_on\\\": 4102444800}\"; }\n"+script)
		}
	}
	ocean := func(status int, team string) func(*world) {
		return func(w *world) {
			w.Setenv("DIGITALOCEAN_TOKEN", "made-up")
			w.answers("api.digitalocean.com", func(req *http.Request, _ string) (int, string) {
				if req.Method+req.URL.Path != "GET/v2/account" || req.Header.Get("Authorization") != "Bearer made-up" {
					w.Errorf("DigitalOcean is asked %s %s", req.Method, req.URL)
				}
				return status, `{"account": {"uuid": "of-a-person", "team": {"uuid": "` + team + `", "name": "a"}}}`
			})
		}
	}
	onAWS := map[string]string{"region": "eu-central-1", "account_id": "111111111111"}
	onAzure := map[string]string{"subscription_id": mine, "tenant_id": mine}
	onOcean := map[string]string{"team_uuid": mine}

	for name, x := range map[string]struct {
		provider string
		said     map[string]string
		prepare  func(*world)
		says     []string // of the error, or none
	}{
		"aws":              {"aws", onAWS, aws(always(200, identity("111111111111"))), nil},
		"aws, another":     {"aws", onAWS, aws(always(200, identity("222222222222"))), []string{"for the account 222222222222", "account_id of this stack is 111111111111", "AWS_PROFILE"}},
		"aws, no answer":   {"aws", onAWS, aws(always(403, `<ErrorResponse><Error><Code>InvalidClientTokenId</Code><Message>made-up-in-an-error</Message></Error></ErrorResponse>`)), []string{"HTTP 403 and InvalidClientTokenId"}},
		"aws, nonsense":    {"aws", onAWS, aws(always(200, `<html>made-up-in-an-error</html>`)), []string{"can't be compared"}},
		"azure":            {"azure", onAzure, azure(mine), nil},
		"azure, another":   {"azure", onAzure, azure(theirs), []string{"for the account " + theirs, "tenant_id of this stack is " + mine, "az login --tenant " + mine}},
		"az":               {"azure", onAzure, cli("say " + tokenOf(mine)), nil},
		"az, with more":    {"azure", onAzure, cli("case \"$*\" in *'--tenant " + mine + "'*) say " + tokenOf(mine) + ";; *) say " + tokenOf(theirs) + ";; esac"), nil},
		"az, another":      {"azure", onAzure, cli("case \"$*\" in *--tenant*) exit 1;; *) say " + tokenOf(theirs) + ";; esac"), []string{"for the account " + theirs, mine}},
		"az, no tenant":    {"azure", onAzure, cli("say made-up-opaque"), []string{"can't be compared"}},
		"digitalocean":     {"digitalocean", onOcean, ocean(200, mine), nil},
		"another team":     {"digitalocean", onOcean, ocean(200, theirs), []string{"for the account " + theirs, "team_uuid of this stack is " + mine, "DIGITALOCEAN_TOKEN"}},
		"may not read it":  {"digitalocean", onOcean, ocean(403, theirs), []string{"account:read", "HTTP 403"}},
		"a team of before": {"digitalocean", onOcean, ocean(200, ""), []string{"can't be compared"}},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			x.prepare(w)
			at := map[string]string{"aws": ccapi, "azure": arm, "digitalocean": "https://api.digitalocean.com/v2/vpcs"}[x.provider]
			built, err := Build(x.provider, map[string]any{"service": "cloudcontrolapi"})
			if err != nil {
				t.Fatal(err)
			}
			v := valuesOf(t, x.provider, x.said)
			a := built.(restexec.Placed).For(v, mayOf(t, x.provider, v, mustURL(t, at).Host))
			for range 2 {
				req, _ := http.NewRequest("GET", at, nil)
				err = a.Apply(req)
				if x.says == nil && (err != nil || req.Header.Get("Authorization") == "") {
					t.Fatalf("%v, with %v", err, req.Header)
				}
				if x.says != nil && (err == nil || len(req.Header) > 0) {
					t.Fatalf("%v, with %v", err, req.Header)
				}
			}
			for _, text := range x.says {
				if !strings.Contains(err.Error(), text) {
					t.Errorf("it lacks %q: %v", text, err)
				}
			}
			if x.says != nil && strings.Contains(err.Error(), "made-up") {
				t.Errorf("it shows %v", err)
			}
			if n := len(w.got); x.says == nil && x.provider != "azure" && n != 1 {
				t.Errorf("the account was asked for %d times", n)
			}
			if tried := offline.Tried(); len(tried) > 0 {
				t.Errorf("it also tried %v", tried)
			}
		})
	}
}
