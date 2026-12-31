package auth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	sigv4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	awscreds "github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/smithy-go"
	"github.com/aws/smithy-go/logging"

	"github.com/ubiquex/ubx-provider-dynamic/internal/hosts"
	"github.com/ubiquex/ubx-provider-dynamic/internal/restexec"
	"github.com/ubiquex/ubx-provider-dynamic/internal/secret"
	"github.com/ubiquex/ubx-provider-dynamic/internal/settings"
)

// aws_sigv4 is UBI-158 Phase 4 Checkpoint 2's own real signer, completing
// the interface Phase 2 stubbed. See sigV4Params' own doc comment for
// config shape; the interface itself needed no change (see the doc comment
// this file's own predecessor left, confirmed correct below).
//
// Real, confirmed finding, not assumed: restexec.Authenticator's own
// Apply(req *http.Request) error already carries everything a real SigV4
// signer needs -- AWS SigV4 signs over the method, URL, headers, and a
// SHA-256 hash of the body, all present on *http.Request by the time Apply
// runs. The one real wrinkle (reading req.Body to hash it consumes the
// reader) is solved via req.GetBody, already populated for every real
// request restexec.Client/wireexec build (a *bytes.Reader body), confirmed
// live in sigv4_test.go's own TestGetBodyIsPopulatedForBytesReaderBody
// (Phase 2) and re-verified this session against real signed requests
// (TestSigV4_RealListQueuesAgainstLiveAWS). No interface change was needed.
func init() {
	Register("aws_sigv4", buildSigV4, func(params map[string]any) (Needs, error) {
		var p sigV4Params
		if err := paramsAs(params, &p); err != nil {
			return Needs{}, err
		}
		n := Needs{Environment: []string{"AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN"}}
		if p.CredentialSource == "profile" || p.CredentialSource == "instance_role" {
			n = Needs{Environment: slices.Clone(awsEnvironment), Hosts: slices.Clone(awsLogins)}
		}
		return n, nil
	})
	// aws is the login of ubx's own provider for AWS: from where the SDK and the CLI
	// of AWS have it, in the order that they have. The region is the one of the stack.
	Register("aws", func(params map[string]any) (restexec.Authenticator, error) {
		p := sigV4Params{CredentialSource: "chain"}
		p.Service, _ = params["service"].(string)
		if p.Service == "" {
			return nil, errors.New("a login of AWS needs the service that it is for")
		}
		return &sigV4Auth{params: p, login: new(awsLogin), signer: sigv4.NewSigner()}, nil
	}, func(map[string]any) (Needs, error) {
		return Needs{Environment: slices.Clone(awsEnvironment), Hosts: slices.Clone(awsLogins)}, nil
	})
}

const awsDo = "Run `aws sso login` or `aws login`, or set AWS_PROFILE, or AWS_ACCESS_KEY_ID and AWS_SECRET_ACCESS_KEY. `aws sts get-caller-identity` shows whether the login works"

// ofAWS are the hosts of AWS. A signature is for the one host that it was made for,
// so it can be any of them.
var ofAWS = regexp.MustCompile(`(?i)^[a-z0-9.-]+\.(amazonaws\.com|amazonaws\.com\.cn|amazonaws\.eu)$`)

// awsEnvironment are the variables with which the SDK of AWS finds a login. It reads
// more, and they aren't for that: how often it tries again, and other addresses for
// its services (AWS_ENDPOINT_URL), which are a way around the hosts that a
// provider declares.
var awsEnvironment = []string{
	"AWS_PROFILE", "AWS_DEFAULT_PROFILE", "AWS_CONFIG_FILE", "AWS_SHARED_CREDENTIALS_FILE",
	"AWS_ACCESS_KEY_ID", "AWS_ACCESS_KEY", "AWS_SECRET_ACCESS_KEY", "AWS_SECRET_KEY", "AWS_SESSION_TOKEN",
	"AWS_ROLE_ARN", "AWS_ROLE_SESSION_NAME", "AWS_WEB_IDENTITY_TOKEN_FILE", "AWS_LOGIN_CACHE_DIRECTORY",
	"AWS_CONTAINER_CREDENTIALS_FULL_URI", "AWS_CONTAINER_CREDENTIALS_RELATIVE_URI",
	"AWS_CONTAINER_AUTHORIZATION_TOKEN", "AWS_CONTAINER_AUTHORIZATION_TOKEN_FILE",
	"AWS_EC2_METADATA_DISABLED",
}

// awsLogins are the hosts that give a login: for a role and for a single sign-on
// (sts, sso and oidc), and for one that `aws login` made (signin).
var awsLogins = []string{
	"*.amazonaws.com", "*.amazonaws.com.cn", "*.amazonaws.eu",
	"*.signin.aws.amazon.com", "*.signin.amazonaws.cn", "*.signin.amazonaws-us-gov.com", "*.signin.amazonaws-eusc.eu",
}

// sigV4Params is [dynamic_providers.<name>.auth.params]'s own shape for
// this type:
//
//	type = "aws_sigv4"
//	[dynamic_providers.<name>.auth.params]
//	region = "us-east-1"
//	service = "sqs"
//	credential_source = "env"
//	# profile is only read when credential_source = "profile"; empty means
//	# the real, standard AWS_PROFILE env var / "default", exactly like
//	# every other real AWS SDK/CLI.
//	profile = ""
type sigV4Params struct {
	Region  string `json:"region"`
	Service string `json:"service"`
	// CredentialSource names where this signer gets its AWS credentials
	// from -- the same three real, standard sources every AWS SDK
	// supports: "env" (AWS_ACCESS_KEY_ID/AWS_SECRET_ACCESS_KEY/
	// AWS_SESSION_TOKEN, matching this package's own env-reference-only
	// discipline -- SigV4's env var NAMES are themselves the real, fixed
	// AWS standard, not a config-supplied name the way apikey.go's own
	// header value source is), "profile" (a named ~/.aws/credentials
	// profile, resolved via the real, standard aws-sdk-go-v2/config
	// loader), or "instance_role" (EC2/ECS/Lambda ambient credentials via
	// the real IMDS/container-credentials chain, no explicit secret at
	// all).
	CredentialSource string `json:"credential_source"`
	Profile          string `json:"profile"`
}

type sigV4Auth struct {
	params sigV4Params
	login  *awsLogin
	v      settings.Values
	hosts  *hosts.Allowed
	signer *sigv4.Signer
}

// awsLogin is the login itself, which is the same for every region. It is looked
// for with the first request, because AWS gives one for a role at an address of
// the stack's region, and China has others than the rest.
type awsLogin struct {
	mu    sync.Mutex
	creds awssdk.Credentials
	got   time.Time
}

func (l *awsLogin) get(ctx context.Context, p sigV4Params, v settings.Values, may *hosts.Allowed) (awssdk.Credentials, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.creds.HasKeys() && (!l.creds.CanExpire || time.Now().Before(renews(l.got, l.creds.Expires))) {
		return l.creds, nil
	}
	creds, err := findAWS(ctx, p, v, may)
	if err != nil && l.creds.HasKeys() && time.Now().Before(l.creds.Expires) {
		return l.creds, nil // as in login.get
	}
	if err == nil {
		l.creds, l.got = creds, time.Now()
	}
	return creds, err
}

// findAWS reads the variables and the files again each time, so that a login which
// somebody has renewed there counts. It is for the account of the settings.
func findAWS(ctx context.Context, p sigV4Params, v settings.Values, may *hosts.Allowed) (awssdk.Credentials, error) {
	from, err := resolveCredentialsProvider(p, may)
	if err != nil {
		return awssdk.Credentials{}, err
	}
	knowVariables(awsEnvironment)
	var creds awssdk.Credentials
	inSilence(func() { creds, err = from.Retrieve(ctx) })
	secret.Know(creds.AccessKeyID, creds.SecretAccessKey, creds.SessionToken)
	if err == nil {
		err = awsAccount(ctx, v, may, creds)
	}
	if err != nil {
		return awssdk.Credentials{}, err
	}
	return creds, nil
}

var silence sync.Mutex

// inSilence is for the program that a profile can name (credential_process). The SDK
// gives it the stderr of the provider, which is a log, and nobody knows what such a
// program writes there. It has no way to say another one.
func inSilence(f func()) {
	silence.Lock()
	defer silence.Unlock()
	nowhere, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err == nil {
		defer nowhere.Close()
		defer func(was *os.File) { os.Stderr = was }(os.Stderr)
		os.Stderr = nowhere
	}
	f()
}

// Renew is as in login. AWS says it with a code: ExpiredTokenException, or
// ExpiredToken in its older APIs.
func (a *sigV4Auth) Renew(req *http.Request, no *restexec.APIError) bool {
	if !strings.Contains(no.Body, "ExpiredToken") {
		return false
	}
	is := func(c awssdk.Credentials) bool {
		return strings.Contains(req.Header.Get("Authorization"), "Credential="+c.AccessKeyID+"/") && req.Header.Get("X-Amz-Security-Token") == c.SessionToken
	}
	l := a.login
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.creds.HasKeys() && !is(l.creds) {
		return true
	}
	creds, err := findAWS(req.Context(), a.params, a.v, a.hosts)
	if err != nil || is(creds) {
		return false
	}
	l.creds, l.got = creds, time.Now()
	return true
}

func buildSigV4(params map[string]any) (restexec.Authenticator, error) {
	var p sigV4Params
	if err := paramsAs(params, &p); err != nil {
		return nil, fmt.Errorf("aws_sigv4: parse params: %w", err)
	}
	if p.Region == "" {
		return nil, fmt.Errorf("aws_sigv4: region is required")
	}
	if p.Service == "" {
		return nil, fmt.Errorf("aws_sigv4: service is required")
	}

	if !slices.Contains([]string{"", "env", "profile", "instance_role"}, p.CredentialSource) {
		return nil, fmt.Errorf("aws_sigv4: unrecognized credential_source %q (want one of: env, profile, instance_role)", p.CredentialSource)
	}

	return &sigV4Auth{params: p, login: new(awsLogin), signer: sigv4.NewSigner()}, nil
}

// resolveCredentialsProvider builds the real, standard AWS credentials
// chain for p.CredentialSource. awsLogin keeps what it gives.
func resolveCredentialsProvider(p sigV4Params, may *hosts.Allowed) (awssdk.CredentialsProvider, error) {
	switch p.CredentialSource {
	case "", "env":
		akid, ok1 := os.LookupEnv("AWS_ACCESS_KEY_ID")
		secret, ok2 := os.LookupEnv("AWS_SECRET_ACCESS_KEY")
		if !ok1 || akid == "" || !ok2 || secret == "" {
			return nil, unset("AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY")
		}
		token := os.Getenv("AWS_SESSION_TOKEN")
		return awssdk.NewCredentialsCache(awscreds.NewStaticCredentialsProvider(akid, secret, token)), nil
	case "profile":
		opts := []func(*awsconfig.LoadOptions) error{awsconfig.WithRegion(p.Region), awsconfig.WithHTTPClient(awsClient(may)), awsconfig.WithLogger(logging.Nop{})}
		if p.Profile != "" {
			opts = append(opts, awsconfig.WithSharedConfigProfile(p.Profile))
		}
		cfg, err := awsconfig.LoadDefaultConfig(context.Background(), opts...)
		if err != nil {
			return nil, fmt.Errorf("load AWS config: %w", err)
		}
		return cfg.Credentials, nil
	case "instance_role", "chain":
		// The real, standard default chain (env -> shared config -> real
		// EC2/ECS/Lambda IMDS/container-credentials) -- deliberately no
		// explicit profile/static override here, since "instance_role"
		// means "use whatever ambient role this process is already
		// running as," the AWS provider binary's own real default posture.
		cfg, err := awsconfig.LoadDefaultConfig(context.Background(), awsconfig.WithRegion(p.Region), awsconfig.WithHTTPClient(awsClient(may)), awsconfig.WithLogger(logging.Nop{}))
		if err != nil {
			return nil, fmt.Errorf("load AWS config: %w", err)
		}
		return cfg.Credentials, nil
	default:
		return nil, fmt.Errorf("unrecognized credential_source %q (want one of: env, profile, instance_role)", p.CredentialSource)
	}
}

// Apply signs req in place with real AWS SigV4 -- canonical request
// construction, body hashing, and the header set AWS's own signature
// verification requires (Authorization, X-Amz-Date, and X-Amz-Security-Token
// when a session token is present), all performed by
// aws-sdk-go-v2/aws/signer/v4's own real, standard Signer -- this package
// does not hand-roll canonicalization.
func (a *sigV4Auth) Apply(req *http.Request) error {
	if req.URL.Scheme != "https" || hosts.Port(req.URL) != "443" || !ofAWS.MatchString(req.URL.Hostname()) {
		return problemf("the login of AWS is only sent to AWS, and this request is for %s", req.URL.Host)
	}
	ctx := req.Context()
	creds, err := a.login.get(ctx, a.params, a.v, a.hosts)
	if err != nil {
		return awsSays(err)
	}

	payloadHash, err := hashBody(req)
	if err != nil {
		return fmt.Errorf("aws_sigv4: hash request body: %w", err)
	}
	// SigV4 requires the payload hash on its own real header too --
	// AWS's own signature verification recomputes and compares it, not
	// just trusts what went into the canonical request string.
	req.Header.Set("X-Amz-Content-Sha256", payloadHash)

	if err := a.signer.SignHTTP(ctx, creds, req, payloadHash, a.params.Service, a.params.Region, time.Now()); err != nil {
		return fmt.Errorf("aws_sigv4: sign request: %w", err)
	}
	return nil
}

// For signs for the region of a stack. The one in the params is only for a spec.
func (a *sigV4Auth) For(v settings.Values, may *hosts.Allowed) restexec.Authenticator {
	out := *a
	out.v, out.hosts = v, may
	if region := v.Get("region"); region != "" {
		out.params.Region = region
	}
	return &out
}

// awsClient is what the SDK of AWS asks for a login with. A profile can name other
// addresses for its services (endpoint_url), and that isn't a way to send a login
// to a host that nobody declared.
func awsClient(may *hosts.Allowed) awsconfig.HTTPClient {
	return awshttp.NewBuildableClient().WithTransportOptions(func(t *http.Transport) { may.Guard(t, machine) })
}

// awsSays is why there is no login for AWS. The SDK has a text for each place that it
// looked at, with what was in the file or in the answer. Only the code of an error is
// shown, such as ExpiredToken or InvalidGrantException.
func awsSays(err error) error {
	why := "there is none in the variables, in a profile or in this machine"
	later := false
	var there *hosts.Refused
	var no smithy.APIError
	var answer *awshttp.ResponseError
	var p *problem
	var profile awsconfig.SharedConfigProfileNotExistError
	switch {
	case errors.As(err, &there):
		why = there.Error()
	case errors.As(err, &p) && p.whole:
		return p
	case errors.As(err, &p):
		why, later = p.text, p.later
	case errors.As(err, &no) && word(no.ErrorCode()):
		why = "AWS says " + no.ErrorCode()
		later = no.ErrorFault() == smithy.FaultServer
	case errors.As(err, &answer) && answer.HTTPResponse() != nil && answer.HTTPResponse().Request != nil && !machine(answer.HTTPResponse().Request.URL.Hostname()):
		p := refused(answer.HTTPResponse().Request.URL.Host, answer.HTTPStatusCode(), "")
		why, later = p.text, p.later
	case errors.As(err, &profile):
		why = "there is no profile " + profile.Profile
	default:
		// Most machines have nothing at 169.254.169.254, and that says nothing. One that
		// takes a connection there has something.
		if text, l := saysHTTP(err); text != "" && (!strings.Contains(text, "169.254.169.254") || strings.HasPrefix(text, "the connection ended")) {
			why, later = text, l
		}
	}
	return &problem{text: fmt.Sprintf("no login for AWS: %s. %s", why, awsDo), later: later}
}

// hashBody computes the real, hex-encoded SHA-256 the signer needs,
// restoring req.Body afterward via req.GetBody so the actual send still
// gets the full, unconsumed body -- see this file's own doc comment for why
// req.GetBody is always populated here (restexec/wireexec always build
// request bodies from a *bytes.Reader). A nil body (GET/DELETE, or a
// JSON-RPC/Query request with an empty real payload) hashes to the same
// well-known real empty-string SHA-256 AWS itself expects.
func hashBody(req *http.Request) (string, error) {
	if req.Body == nil {
		sum := sha256.Sum256(nil)
		return hex.EncodeToString(sum[:]), nil
	}
	if req.GetBody == nil {
		return "", fmt.Errorf("request body has no GetBody -- not a *bytes.Reader-backed request")
	}
	raw, err := io.ReadAll(req.Body)
	if err != nil {
		return "", fmt.Errorf("read body: %w", err)
	}
	sum := sha256.Sum256(raw)
	fresh, err := req.GetBody()
	if err != nil {
		return "", fmt.Errorf("restore body via GetBody: %w", err)
	}
	req.Body = fresh
	return hex.EncodeToString(sum[:]), nil
}
