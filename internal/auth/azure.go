package auth

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/cloud"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"

	"github.com/ubiquex/ubx-provider-dynamic/internal/secret"
)

// azure has the places of DefaultAzureCredential, without the ones of an editor:
// https://learn.microsoft.com/en-us/azure/developer/go/sdk/authentication/credential-chains
// A token is for management.azure.com, where all of its types are.
var azure = &own{
	is: "Azure", do: "Run `az login`, or set AZURE_TENANT_ID, AZURE_CLIENT_ID and AZURE_CLIENT_SECRET",
	needs: Needs{
		Environment: []string{
			"AZURE_TENANT_ID", "AZURE_CLIENT_ID", "AZURE_CLIENT_SECRET", "AZURE_CLIENT_CERTIFICATE_PATH", "AZURE_CLIENT_CERTIFICATE_PASSWORD",
			"AZURE_FEDERATED_TOKEN_FILE",
			"IDENTITY_ENDPOINT", "IDENTITY_HEADER", "IMDS_ENDPOINT", "MSI_ENDPOINT",
			"AZURE_CONFIG_DIR",
		},
		Hosts: []string{azureGives},
	},
	goes: at("management.azure.com"), to: "management.azure.com",
	find: findAzure, account: azureTenant,
}

const (
	azureScope = "https://management.azure.com/.default"
	azureGives = "login.microsoftonline.com"
)

func findAzure(ctx context.Context, l *login) (*pass, error) {
	client, err := asks(l.may, azureGives)
	if err != nil {
		return nil, err
	}
	// The cloud is said here, because the library takes the address of the login from
	// a variable otherwise. The client tries again itself.
	how := azcore.ClientOptions{Cloud: cloud.AzurePublic, Transport: client, Retry: policy.RetryOptions{MaxRetries: -1}}
	tenant, id := os.Getenv("AZURE_TENANT_ID"), os.Getenv("AZURE_CLIENT_ID")
	if tenant == "" {
		tenant = l.v.Get("tenant_id")
	}

	password, certificate, federated := os.Getenv("AZURE_CLIENT_SECRET"), os.Getenv("AZURE_CLIENT_CERTIFICATE_PATH"), os.Getenv("AZURE_FEDERATED_TOKEN_FILE")
	if password != "" || certificate != "" || federated != "" {
		if id == "" || tenant == "" {
			return nil, problemf("there is a secret, a certificate or a file with a token in the variables, and AZURE_CLIENT_ID and AZURE_TENANT_ID have to be set with it")
		}
	}
	switch {
	case password != "":
		made, err := azidentity.NewClientSecretCredential(tenant, id, password, &azidentity.ClientSecretCredentialOptions{ClientOptions: how, DisableInstanceDiscovery: true})
		return azureToken(ctx, client, "the secret in AZURE_CLIENT_SECRET", made, err)
	case certificate != "":
		raw, err := os.ReadFile(certificate)
		if err != nil {
			return nil, problemf("AZURE_CLIENT_CERTIFICATE_PATH names %s, and that can't be read", certificate)
		}
		secret.Know(string(raw))
		certs, key, err := azidentity.ParseCertificates(raw, []byte(os.Getenv("AZURE_CLIENT_CERTIFICATE_PASSWORD")))
		if err != nil {
			return nil, problemf("%s isn't a certificate with its key, or AZURE_CLIENT_CERTIFICATE_PASSWORD isn't its password", certificate)
		}
		made, err := azidentity.NewClientCertificateCredential(tenant, id, certs, key, &azidentity.ClientCertificateCredentialOptions{ClientOptions: how, DisableInstanceDiscovery: true})
		return azureToken(ctx, client, "the certificate in "+certificate, made, err)
	case federated != "":
		if _, err := os.Stat(federated); err != nil {
			return nil, problemf("AZURE_FEDERATED_TOKEN_FILE names %s, and that can't be read", federated)
		}
		if raw, err := os.ReadFile(federated); err == nil {
			secret.Know(string(raw))
		}
		made, err := azidentity.NewWorkloadIdentityCredential(&azidentity.WorkloadIdentityCredentialOptions{ClientOptions: how, ClientID: id, TenantID: tenant, TokenFilePath: federated, DisableInstanceDiscovery: true})
		return azureToken(ctx, client, "the token in "+federated, made, err)
	}

	// A machine of another cloud answers at the same address, and one of Azure can be
	// without an identity. Then it is az. A variable for it is there on purpose.
	name, _ := firstOf("IDENTITY_ENDPOINT", "MSI_ENDPOINT")
	if name != "" || answers(ctx, "169.254.169.254:80") {
		options := &azidentity.ManagedIdentityCredentialOptions{ClientOptions: how}
		if id != "" {
			options.ID = azidentity.ClientID(id)
		}
		made, err := azidentity.NewManagedIdentityCredential(options)
		p, err := azureToken(ctx, client, "the identity of this machine", made, err)
		var no *problem
		if err == nil || name != "" || errors.As(err, &no) && no.later {
			return p, err
		}
	}

	p, err := azureCLI(ctx)
	if want := l.v.Get("tenant_id"); err == nil && want != "" && !strings.EqualFold(tenantOf(strings.TrimPrefix(p.header.Get("Authorization"), "Bearer ")), want) {
		// az can have a login for more tenants, and the one it uses is another. It isn't
		// asked for the tenant at once, because some of its logins don't take that.
		if there, err := azureCLI(ctx, "--tenant", want); err == nil {
			return there, nil
		}
	}
	return p, err
}

// azureCLI is the login that `az login` made. az renews it.
func azureCLI(ctx context.Context, more ...string) (*pass, error) {
	args := append([]string{"account", "get-access-token", "--output", "json", "--resource", "https://management.azure.com/"}, more...)
	raw, err := run(ctx, "`az account get-access-token`", nil, "az", args...)
	if err != nil {
		return nil, says(err).with("there is nothing in the variables, this machine has no identity, and %s")
	}
	var token struct {
		Is    string `json:"accessToken"`
		Until int64  `json:"expires_on"` // since az 2.54
		Local string `json:"expiresOn"`
	}
	if json.Unmarshal(raw, &token) != nil || token.Is == "" {
		return nil, problemf("`az account get-access-token` gives an answer without a token")
	}
	until := time.Unix(token.Until, 0)
	if token.Until == 0 {
		if until, err = time.ParseInLocation("2006-01-02 15:04:05.999999", token.Local, time.Local); err != nil {
			until = time.Now().Add(5 * time.Minute)
		}
	}
	return bearer(token.Is, until), nil
}

var aadsts = regexp.MustCompile(`\bAADSTS[0-9]{4,8}\b`)

// azureToken asks one place for a token. Of an error only the number is shown, which
// Microsoft explains at https://login.microsoftonline.com/error. The text has the
// whole answer in it.
func azureToken(ctx context.Context, client *http.Client, from string, source azcore.TokenCredential, err error) (*pass, error) {
	if err != nil {
		return nil, problemf("%s can't be used", from)
	}
	token, err := source.GetToken(ctx, policy.TokenRequestOptions{Scopes: []string{azureScope}})
	if err == nil {
		return bearer(token.Token, token.ExpiresOn), nil
	}
	if text, later := saysHTTP(errors.Join(err, lost(client))); text != "" {
		return nil, &problem{text: text, later: later}
	}
	var no *azidentity.AuthenticationFailedError
	why, later := "", false
	if errors.As(err, &no) && no.RawResponse != nil {
		p := refused("Microsoft Entra", no.RawResponse.StatusCode, "")
		why, later = " "+p.text, p.later
	}
	if code := aadsts.FindString(err.Error()); code != "" {
		why += ". The code of the error is " + code
	}
	if why == "" {
		why = " there is no login in it"
	}
	return nil, &problem{text: "with " + from + ":" + why, later: later}
}

// answers is that something is at an address in the machine. Outside of a cloud
// nothing is, and a request would wait for long.
func answers(ctx context.Context, address string) bool {
	conn, err := (&net.Dialer{Timeout: time.Second}).DialContext(ctx, "tcp", address)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}
