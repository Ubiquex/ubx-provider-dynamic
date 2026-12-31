// Package secret keeps what a login is made of out of everything that a provider
// says. The texts of the provider itself have none of it. But an API can put the
// request into its answer, and a server between can too, and an error shows what the
// API said.
//
// The state isn't looked at: a thing can have the same value in a property because
// somebody put it there, and another value there would be a wrong state.
package secret

import (
	"cmp"
	"encoding/base64"
	"encoding/json"
	"net/url"
	"slices"
	"strings"
	"sync"
)

// Hidden is what a text has in place of a secret.
const Hidden = "(a login, not shown)"

// least is how long a secret is. A shorter one would be found in words, and no
// provider gives one.
const least = 8

var known struct {
	sync.RWMutex
	all   map[string]bool
	texts []string // each one as it can be written, the longest first
	hide  *strings.Replacer
}

// Know takes a part of a login. From then on Hide takes it out of a text.
func Know(all ...string) {
	known.Lock()
	defer known.Unlock()
	had := len(known.all)
	for _, s := range all {
		add(strings.TrimSpace(s))
		// Of a key with lines, each one is a secret too.
		if strings.Contains(s, "-----BEGIN") && strings.Contains(s, "PRIVATE KEY") {
			_, s, _ = strings.Cut(s[strings.Index(s, "PRIVATE KEY"):], "\n")
			s, _, _ = strings.Cut(s, "-----END")
			for line := range strings.Lines(s) {
				add(strings.TrimSpace(line))
			}
		}
	}
	if len(known.all) == had {
		return
	}
	known.texts = known.texts[:0]
	for s := range known.all {
		known.texts = append(known.texts, spelled(s)...)
	}
	slices.SortFunc(known.texts, func(a, b string) int { return cmp.Or(len(b)-len(a), strings.Compare(a, b)) })
	known.texts = slices.Compact(known.texts)
	pairs := make([]string, 0, 2*len(known.texts))
	for _, s := range known.texts {
		pairs = append(pairs, s, Hidden)
	}
	known.hide = strings.NewReplacer(pairs...)
}

func add(s string) {
	if len(s) < least {
		return
	}
	if known.all == nil {
		known.all = map[string]bool{}
	}
	known.all[s] = true
}

// spelled is a secret as it is in JSON, in JSON in a text of JSON, in an address, in
// a form and in base64.
func spelled(s string) []string {
	quoted := func(s string) string {
		raw, _ := json.Marshal(s)
		return string(raw[1 : len(raw)-1])
	}
	out := []string{s, quoted(s), quoted(quoted(s)), url.QueryEscape(s), url.PathEscape(s)}
	for _, one := range []*base64.Encoding{base64.RawStdEncoding, base64.RawURLEncoding} {
		out = append(out, one.EncodeToString([]byte(s)))
	}
	return out
}

// Hide is a text without what is known.
func Hide(text string) string {
	known.RLock()
	defer known.RUnlock()
	if known.hide == nil {
		return text
	}
	return known.hide.Replace(text)
}

// Error is an error without what is known. It is the same one if there was nothing
// in it.
func Error(err error) error {
	if err == nil {
		return nil
	}
	if text := Hide(err.Error()); text != err.Error() {
		return hidden(text)
	}
	return err
}

type hidden string

func (e hidden) Error() string { return string(e) }
