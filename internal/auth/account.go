package auth

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	sigv4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"

	"github.com/ubiquex/ubx-provider-dynamic/internal/hosts"
	"github.com/ubiquex/ubx-provider-dynamic/internal/settings"
)

// If a setting names the account of a stack, each login that is found is compared
// with it before a request has it. With another one nothing is read and nothing is
// changed: a stack that is applied with the login of another account would find
// none of its things there, and take them for gone.

// another is that a login is for another account than the one of the settings.
func another(is, account, setting, want, do string) *problem {
	return &problem{text: "the login of " + is + " is for the account " + account + ", and the setting " + setting + " of this stack is " + want + ". No request was sent with it. " + do, whole: true}
}

var anID = regexp.MustCompile(`^[0-9A-Za-z-]{8,64}$`)

// same looks at what who gives as the account of a login.
func same(is, account, setting, want, do string) error {
	switch {
	case !anID.MatchString(account):
		return problemf("%s doesn't say for which account it is, so it can't be compared with the setting %s", is, setting)
	case !strings.EqualFold(account, want):
		return another(is, account, setting, want, do)
	}
	return nil
}

// awsAccount asks AWS whose keys these are. Everybody may ask that, also a role that
// may do nothing else:
// https://docs.aws.amazon.com/STS/latest/APIReference/API_GetCallerIdentity.html
func awsAccount(ctx context.Context, v settings.Values, may *hosts.Allowed, creds awssdk.Credentials) error {
	want := v.Get("account_id")
	if want == "" {
		return nil
	}
	at, err := v.Fill("https://sts.{region}.{domain}/")
	if err != nil {
		return problemf("%s", err)
	}
	client, err := asks(may, "*.amazonaws.com", "*.amazonaws.com.cn", "*.amazonaws.eu")
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, at, strings.NewReader("Action=GetCallerIdentity&Version=2011-06-15"))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=utf-8")
	hash, err := hashBody(req)
	if err != nil {
		return err
	}
	if err := sigv4.NewSigner().SignHTTP(ctx, creds, req, hash, "sts", v.Get("region"), time.Now()); err != nil {
		return err
	}
	var says struct {
		Account string `xml:"GetCallerIdentityResult>Account"`
		Code    string `xml:"Error>Code"`
	}
	status, err := ask(client, req, func(raw []byte) { _ = xml.Unmarshal(raw, &says) })
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return refused(req.URL.Host, status, says.Code)
	}
	return same("AWS", says.Account, "account_id", want, "Choose a login for that account, for example with AWS_PROFILE. `aws sts get-caller-identity` shows the account of a login")
}

// azureTenant looks at the tenant in the token.
func azureTenant(_ context.Context, l *login, p *pass) error {
	want := l.v.Get("tenant_id")
	if want == "" {
		return nil
	}
	return same("Azure", tenantOf(strings.TrimPrefix(p.header.Get("Authorization"), "Bearer ")), "tenant_id", want, "Run `az login --tenant "+want+"`, or set AZURE_TENANT_ID and the login of an application there")
}

// tenantOf is the tenant that a token of Azure is for. Microsoft Entra has signed it,
// and it came from there, so here it is only read.
func tenantOf(token string) string {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return ""
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	var claims struct {
		Tenant string `json:"tid"`
	}
	if err != nil || json.Unmarshal(raw, &claims) != nil {
		return ""
	}
	return claims.Tenant
}

// digitalOceanTeam asks whose token it is.
func digitalOceanTeam(ctx context.Context, l *login, p *pass) error {
	want := l.v.Get("team_uuid")
	if want == "" {
		return nil
	}
	client, err := asks(l.may, "api.digitalocean.com")
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.digitalocean.com/v2/account", nil)
	if err != nil {
		return err
	}
	req.Header = p.header.Clone()
	var says struct {
		Account struct {
			Team struct {
				ID string `json:"uuid"`
			} `json:"team"`
		} `json:"account"`
	}
	status, err := ask(client, req, func(raw []byte) { _ = json.Unmarshal(raw, &says) })
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return refused("/v2/account of DigitalOcean", status, "").with("the setting team_uuid can only be compared if the token can read the account (account:read), and %s")
	}
	return same("DigitalOcean", says.Account.Team.ID, "team_uuid", want, "Set DIGITALOCEAN_TOKEN to a token of that team. `doctl account get --output json` shows the team of a token")
}

// ask sends a request about a login, and gives its answer to read.
func ask(client *http.Client, req *http.Request, read func([]byte)) (status int, err error) {
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return 0, err
	}
	read(raw)
	return resp.StatusCode, nil
}
