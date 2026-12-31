package auth

import (
	"encoding/base64"
	"encoding/json"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/ubiquex/ubx-provider-dynamic/internal/restexec"
)

var hush = regexp.MustCompile(`(?i)[a-z0-9._-]*hush[a-z0-9._-]*`)

// everything is what is in the machine: the variables, and the files.
func (w *world) everything(but ...string) string {
	var out strings.Builder
	for _, v := range os.Environ() {
		if hush.MatchString(v) {
			out.WriteString(v + "\n")
		}
	}
	err := filepath.WalkDir(w.home, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || slices.ContainsFunc(but, func(one string) bool { return strings.Contains(path, one) }) {
			return err
		}
		raw, err := os.ReadFile(path)
		out.Write(raw)
		out.WriteString("\n")
		return err
	})
	if err != nil {
		w.Error(err)
	}
	return out.String()
}

// echo answers with all that was asked and all that there is, wherever an answer of
// somebody who gives logins has a text.
func (w *world) echo(rw http.ResponseWriter, req *http.Request, body string) {
	var head strings.Builder
	_ = req.Header.Write(&head)
	all := req.URL.String() + "\n" + head.String() + body + "\n" + w.everything()
	status := http.StatusForbidden
	if w.fail == "nonsense" {
		status = http.StatusOK
	}
	if strings.HasPrefix(req.Host, "sts.") && strings.HasSuffix(req.Host, ".amazonaws.com") {
		rw.WriteHeader(status)
		text := strings.NewReplacer("&", "&amp;", "<", "&lt;").Replace(all)
		_, _ = rw.Write([]byte("<ErrorResponse><Error><Code>" + text + "</Code><Message>" + text + "</Message></Error></ErrorResponse>"))
		return
	}
	says := map[string]any{}
	for _, name := range []string{"error", "error_description", "error_uri", "message", "Message", "code", "Code", "__type", "correlation_id"} {
		says[name] = all
	}
	if w.fail == "nonsense" {
		says = map[string]any{"access_token": map[string]string{"a": all}, "accessToken": 7, "expires_in": all, "AccessKeyId": []string{all}, "roleCredentials": all, "value": 7, "token_endpoint": all}
	}
	rw.Header().Set("Content-Type", "application/json")
	rw.WriteHeader(status)
	_ = json.NewEncoder(rw).Encode(says)
}

// A made-up secret is in each place where a login can come from: they all have
// "hush" in them, and there is the key of a certificate or of an account. First the
// API refuses each request and says all of them in its answer. Then who gives the
// login fails, and says all that it knows. None of them is in what comes out.
func TestNothingOfALogin(t *testing.T) {
	all := map[string]way{}
	for name, x := range ways {
		all[name] = x
	}
	_, key := aKey(t)
	cert, certKey := aKey(t)
	const server = "https://k8s.example.com:6443"
	in := func(user string, more ...string) way {
		return way{provider: "kubernetes", at: server + "/api", said: map[string]string{"server": server}, prepare: func(w *world) {
			w.file(".kube/config", strings.Replace(kubeconfigOf(server, "", user), "server: "+server, "server: "+server+"\n    proxy-url: http://me:hush-of-a-proxy@proxy.example.com", 1))
			if strings.HasPrefix(user, "tokenFile") {
				w.file(".kube/the-token", "hush-from-a-file\n")
			}
			w.program("a-plugin", `echo '{"status": {"token": "hush-from-a-program"}}'`)
		}}
	}
	all["kubernetes: a token"] = in("token: hush-token")
	all["kubernetes: a file"] = in("tokenFile: the-token")
	all["kubernetes: a certificate"] = in("client-certificate-data: " + base64.StdEncoding.EncodeToString([]byte(cert)) + "\n    client-key-data: " + base64.StdEncoding.EncodeToString([]byte(certKey)))
	all["kubernetes: a program"] = in("exec: {apiVersion: client.authentication.k8s.io/v1, command: a-plugin, env: [{name: MADE_UP_TOKEN, value: hush-of-the-kubeconfig}]}")
	all["kubernetes: a password"] = in("username: me\n    password: hush-password")
	all["azure: a certificate with a password"] = way{provider: "azure", at: arm, prepare: func(w *world) {
		w.env(map[string]string{"AZURE_TENANT_ID": tenant, "AZURE_CLIENT_ID": "made-up-id", "AZURE_CLIENT_CERTIFICATE_PATH": w.file("cert.pem", cert+key), "AZURE_CLIENT_CERTIFICATE_PASSWORD": "hush-password"})
	}}

	stderr := os.Stderr
	file, err := os.Create(filepath.Join(t.TempDir(), "stderr"))
	if err != nil {
		t.Fatal(err)
	}
	os.Stderr = file
	log.SetOutput(file)
	defer func() { os.Stderr = stderr; log.SetOutput(stderr) }()

	for name, x := range all {
		for _, how := range []string{"", "refuses", "nonsense"} {
			t.Run(name+", "+how, func(t *testing.T) {
				w := newWorld(t)
				w.fail = how
				x.prepare(w)
				w.Setenv("HTTP_PROXY", "http://me:hush-of-a-proxy@proxy.example.com") // no request here goes by http to a name
				req, err := w.apply(x.provider, x.at, x.said)
				keys := regexp.MustCompile(`(?m)^[A-Za-z0-9+/=]{40,}$`)
				check := func(where, text string) {
					t.Helper()
					if found := hush.FindString(text); found != "" {
						t.Errorf("%s has %s: %.300s", where, found, text)
					}
					private := w.everything()
					for from := 0; ; {
						i := strings.Index(private[from:], "-----BEGIN PRIVATE KEY")
						if i < 0 {
							break
						}
						from += i + 20
						block, _, _ := strings.Cut(private[from:], "-----END")
						for _, line := range keys.FindAllString(strings.ReplaceAll(block, `\n`, "\n"), -1) {
							if strings.Contains(text, line) {
								t.Fatalf("%s has a line of a private key", where)
							}
						}
					}
				}
				if err != nil {
					check("the error", err.Error())
					if how == "" && !strings.Contains(name, "password") {
						t.Error(err)
					}
					return
				}
				var head strings.Builder
				_ = req.Header.Write(&head)
				// Of the files of AWS its SDK reads the keys, and what a request has is another one.
				said := head.String() + w.everything(".aws", "/bin/")
				if !hush.MatchString(said) {
					t.Fatal("the test looks for nothing")
				}
				forms := map[string]string{"plain": said, "of a form": url.QueryEscape(said), "of a path": url.PathEscape(said)}
				once, _ := json.Marshal(said)
				twice, _ := json.Marshal(string(once))
				forms["in JSON"], forms["in JSON in JSON"] = string(once), string(twice)
				for form, text := range forms {
					check("an error of the API, "+form, (&restexec.APIError{StatusCode: 403, Method: "GET", Path: "/", Body: text}).Error())
				}
				for _, one := range hush.FindAllString(head.String(), -1) {
					for _, how := range []*base64.Encoding{base64.StdEncoding, base64.URLEncoding, base64.RawStdEncoding} {
						if e := how.EncodeToString([]byte(one)); strings.Contains((&restexec.APIError{Body: "a " + e}).Error(), strings.TrimRight(e, "=")) && !strings.Contains(one, "Credential") {
							t.Errorf("it shows %s in base64", one)
						}
					}
				}
				for before := 16<<10 - 80; before <= 16<<10; before += 4 { // the text is cut there
					check("a long error", (&restexec.APIError{Body: strings.Repeat("x", before) + "\n" + head.String()}).Error())
				}
			})
		}
	}
	raw, err := os.ReadFile(file.Name())
	if err != nil {
		t.Fatal(err)
	}
	if hush.Match(raw) {
		t.Errorf("the log has %s", hush.Find(raw))
	}
	t.Logf("%d bytes were logged", len(raw))
}
