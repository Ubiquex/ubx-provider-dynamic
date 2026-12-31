package auth

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A file with a login can name what isn't taken here. The one that starts a program
// is the way in for somebody who can write the file, and not the program.
func TestFilesOfGoogleThatAreRefused(t *testing.T) {
	for name, x := range map[string]struct{ text, says string }{
		"a program": {`{"type": "external_account", "audience": "a", "subject_token_type": "urn:ietf:params:oauth:token-type:jwt", "token_url": "https://sts.googleapis.com/v1/token",
			"credential_source": {"executable": {"command": "%s/bin/made-up"}}}`, "names a program"},
		"another cloud": {`{"type": "authorized_user", "client_id": "a", "client_secret": "b", "refresh_token": "c", "universe_domain": "example.com"}`, "another cloud"},
		"another kind":  {`{"type": "made-up"}`, "isn't known here"},
		"no JSON":       {`made-up`, "isn't a file with a login"},
		"another host": {`{"type": "external_account", "audience": "a", "subject_token_type": "urn:ietf:params:oauth:token-type:jwt", "token_url": "https://sts.example.com/v1/token",
			"credential_source": {"file": "%s/subject"}}`, "has an address that isn't one of Google"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.file("subject", "made-up-subject")
			w.program("made-up", "touch "+filepath.Join(w.home, "started"))
			w.Setenv("GOOGLE_EXTERNAL_ACCOUNT_ALLOW_EXECUTABLES", "1")
			w.Setenv("GOOGLE_APPLICATION_CREDENTIALS", w.file("login.json", strings.ReplaceAll(x.text, "%s", w.home)))
			req, err := w.apply("google", pubsub, nil)
			if err == nil || !strings.Contains(err.Error(), x.says) || len(req.Header) > 0 {
				t.Errorf("%v, with %v", err, req.Header)
			}
			if _, err := os.Stat(filepath.Join(w.home, "started")); err == nil {
				t.Error("it has started the program")
			}
		})
	}
}
