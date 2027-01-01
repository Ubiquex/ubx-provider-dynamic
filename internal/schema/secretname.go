package schema

import (
	"regexp"
	"strings"
	"sync"
)

// The words here are those of the engine (core/secretnames.go of ubiquex), so that
// the two don't disagree: what the engine takes for a secret in the settings of a
// stack is looked at here too.
var wordsOfAName = regexp.MustCompile(`[A-Z]+[a-z0-9]*|[a-z0-9]+`)

var (
	secretWords = set("password passwd passphrase passcode pwd pass secret token credential jwt pat authorization cookie dsn apikey accesskey secretkey privatekey authkey authtoken accesstoken clientsecret")
	// keyOf are the words that make a key one that is secret. The ID of a key, or its
	// name, is none.
	keyOf = set("access api app application auth account client encryption hmac license master private service shared signing ssh storage")
	// about are the last words of a name that is about a secret and doesn't hold it:
	// token_url, password_policy.
	about = set("url uri endpoint file path dir directory name type ttl duration lifetime second region length arn host server source process provider engine mode format algorithm audience issuer scope profile policy authentication prefix version expiry expiration age")
	// writtenAs are last words that say in which form a secret is there.
	writtenAs = set("pem base64 b64 data json value content")
)

func set(words string) map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.Fields(words) {
		out[w] = true
	}
	return out
}

var hadWords sync.Map // a name -> its words

func words(name string) []string {
	if had, ok := hadWords.Load(name); ok {
		return had.([]string)
	}
	out := wordsOfAName.FindAllString(name, -1)
	for i, w := range out {
		if out[i] = strings.ToLower(w); !strings.HasSuffix(out[i], "ss") {
			out[i] = strings.TrimSuffix(out[i], "s")
		}
	}
	hadWords.Store(name, out)
	return out
}

// SoundsSecret reports whether the name of an attribute says that it is a secret.
// What is before it are the objects that it is in. The value of a secret, or the
// data, is one by the name of the object.
func SoundsSecret(path ...string) bool {
	name := words(path[len(path)-1])
	for len(name) > 1 && writtenAs[name[len(name)-1]] {
		name = name[:len(name)-1]
	}
	if len(name) == 0 {
		return false
	}
	last := name[len(name)-1]
	if len(name) == 1 && writtenAs[last] && len(path) > 1 {
		return SoundsSecret(path[:len(path)-1]...)
	}
	if about[last] {
		return false
	}
	// The ID of a token or a key is none. That of an access key is one half of a
	// login, and the secret_id of an AppRole is what it logs in with.
	if last == "id" {
		return len(name) == 2 && name[0] == "secret" || len(name) > 2 && name[len(name)-3] == "access" && name[len(name)-2] == "key"
	}
	for i, w := range name {
		if secretWords[w] {
			return true
		}
		if i+1 < len(name) && (keyOf[w] && name[i+1] == "key" || w == "connection" && name[i+1] == "string") && (i+2 == len(name) || w == "access") {
			return true
		}
	}
	return false
}
