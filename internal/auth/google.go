package auth

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"golang.org/x/oauth2"
	googleauth "golang.org/x/oauth2/google"

	"github.com/ubiquex/ubx-provider-dynamic/internal/hosts"
	"github.com/ubiquex/ubx-provider-dynamic/internal/secret"
	"github.com/ubiquex/ubx-provider-dynamic/internal/settings"
)

const cloudPlatform = "https://www.googleapis.com/auth/cloud-platform"

// google has the Application Default Credentials:
// https://cloud.google.com/docs/authentication/application-default-credentials
var google = &own{
	is: "Google Cloud", do: "Run `gcloud auth application-default login`, or set GOOGLE_APPLICATION_CREDENTIALS to the file with a key or a federation",
	needs: Needs{
		Environment: []string{"GOOGLE_APPLICATION_CREDENTIALS", "CLOUDSDK_CONFIG"},
		// The last ones give the token of a job of GitHub Actions, for a federation.
		Hosts: []string{"*.googleapis.com", "*.actions.githubusercontent.com"},
	},
	goes: func(_ settings.Values, u *url.URL) bool {
		return u.Scheme == "https" && hosts.Port(u) == "443" && ofGoogle.MatchString(u.Hostname())
	},
	to:   "an API of Google, such as pubsub.googleapis.com",
	find: findGoogle,
}

// ofGoogle are the hosts of Google's own APIs. A name in front of one belongs to
// somebody else: x.storage.googleapis.com is the bucket of whoever has x. The ones
// of a region are pubsub.europe-west1.rep.googleapis.com:
// https://cloud.google.com/docs/security/compliance/regional-endpoints
var ofGoogle = regexp.MustCompile(`(?i)^[a-z0-9-]+(\.([a-z]+-[a-z]+[0-9]+|us|eu|in)\.rep)?\.googleapis\.com$`)

// googleGives are the hosts that give a login for a file.
var googleGives = []string{"oauth2.googleapis.com", "sts.googleapis.com", "iamcredentials.googleapis.com", "*.actions.githubusercontent.com"}

func findGoogle(ctx context.Context, l *login) (*pass, error) {
	file := os.Getenv("GOOGLE_APPLICATION_CREDENTIALS")
	named := file != ""
	if !named {
		dir := os.Getenv("CLOUDSDK_CONFIG")
		if home, err := os.UserHomeDir(); dir == "" && err == nil {
			dir = filepath.Join(home, ".config", "gcloud")
		}
		file = filepath.Join(dir, "application_default_credentials.json")
	}
	raw, err := os.ReadFile(file)
	switch {
	case err == nil:
		return googleFile(ctx, l, file, raw)
	case named:
		return nil, problemf("GOOGLE_APPLICATION_CREDENTIALS names %s, and that can't be read", file)
	case !errors.Is(err, fs.ErrNotExist):
		return nil, problemf("%s can't be read", file)
	}
	return googleMachine(ctx, l, file)
}

// googleFile is the login in a file: the key of a service account, the login of a
// person that gcloud wrote, or a federation.
func googleFile(ctx context.Context, l *login, file string, raw []byte) (*pass, error) {
	var says struct {
		Type     string `json:"type"`
		Universe string `json:"universe_domain"`
		Quota    string `json:"quota_project_id"`
		Source   struct {
			Executable any               `json:"executable"`
			File       string            `json:"file"`
			URL        string            `json:"url"`
			Headers    map[string]string `json:"headers"`
			Format     struct {
				Type string `json:"type"`
			} `json:"format"`
		} `json:"credential_source"`
		Key     string `json:"private_key"`
		Secret  string `json:"client_secret"`
		Refresh string `json:"refresh_token"`
		Token   string `json:"token_url"`
		Account string `json:"service_account_impersonation_url"`
	}
	if json.Unmarshal(raw, &says) != nil {
		return nil, problemf("%s isn't a file with a login of Google", file)
	}
	kind := googleauth.CredentialsType(says.Type)
	person := kind == googleauth.AuthorizedUser || kind == googleauth.ExternalAccountAuthorizedUser
	switch {
	case !person && !slices.Contains([]googleauth.CredentialsType{googleauth.ServiceAccount, googleauth.ExternalAccount, googleauth.ImpersonatedServiceAccount}, kind):
		return nil, problemf("%s has a kind of login that isn't known here", file)
	case says.Universe != "" && says.Universe != "googleapis.com":
		return nil, problemf("%s has a login for another cloud than googleapis.com", file)
	case says.Source.Executable != nil:
		return nil, problemf("%s names a program that gives a login, and those aren't started here", file)
	}
	if kind == googleauth.ServiceAccount {
		// An old key has an address of before. This one takes all of them.
		var key map[string]any
		if json.Unmarshal(raw, &key) == nil {
			key["token_uri"] = "https://oauth2.googleapis.com/token"
			raw, _ = json.Marshal(key)
		}
	}
	secret.Know(says.Key, says.Secret, says.Refresh)
	for name, v := range says.Source.Headers {
		if strings.EqualFold(name, "Authorization") {
			secret.Know(v[strings.LastIndex(v, " ")+1:])
		}
	}
	if raw, err := os.ReadFile(says.Source.File); err == nil && says.Source.File != "" && says.Source.Format.Type != "json" {
		secret.Know(string(raw))
	}
	// The client refuses another host anyway. Here the error can say which one.
	to, err := hosts.Allow(googleGives)
	if err != nil {
		return nil, err
	}
	for _, address := range []string{says.Token, says.Account, says.Source.URL} {
		if u, err := url.Parse(address); address != "" && (err != nil || !machine(u.Hostname()) && to.Check(u) != nil) {
			return nil, problemf("%s has an address that isn't one of Google or of GitHub Actions, and a login isn't sent there", file)
		}
	}
	client, err := asks(l.may, googleGives...)
	if err != nil {
		return nil, err
	}
	found, err := googleauth.CredentialsFromJSONWithType(context.WithValue(ctx, oauth2.HTTPClient, client), raw, kind, cloudPlatform)
	if err != nil {
		return nil, problemf("%s isn't a file with a login of Google", file)
	}
	token, err := found.TokenSource.Token()
	if err != nil {
		return nil, errors.Join(err, lost(client))
	}
	out := bearer(token.AccessToken, token.Expiry)
	if person {
		// Many APIs want to know who pays, and a person has no project of their own.
		project := l.v.Get("project")
		if project == "" {
			project = says.Quota
		}
		if project != "" {
			out.header.Set("X-Goog-User-Project", project)
		}
	}
	return out, nil
}

// googleMachine is the login that a machine, a container or a function of Google
// has: https://cloud.google.com/compute/docs/access/authenticate-workloads
func googleMachine(ctx context.Context, l *login, file string) (*pass, error) {
	none := problemf("GOOGLE_APPLICATION_CREDENTIALS isn't set, there is no %s, and this isn't a machine of Google with a service account", file)
	if !answers(ctx, "169.254.169.254:80") {
		return nil, none
	}
	client, err := asks(l.may)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://169.254.169.254/computeMetadata/v1/instance/service-accounts/default/token?scopes="+url.QueryEscape(cloudPlatform), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Metadata-Flavor", "Google")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.Header.Get("Metadata-Flavor") != "Google" || resp.StatusCode == http.StatusNotFound {
		return nil, none // a machine of another cloud, or one without a service account
	}
	if resp.StatusCode != http.StatusOK {
		return nil, refused("the metadata server of Google", resp.StatusCode, "")
	}
	var token struct {
		Is      string `json:"access_token"`
		Seconds int    `json:"expires_in"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&token); err != nil || token.Is == "" {
		return nil, problemf("the metadata server of Google gives an answer without a token")
	}
	return bearer(token.Is, time.Now().Add(time.Duration(token.Seconds)*time.Second)), nil
}
