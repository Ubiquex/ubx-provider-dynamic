// Package about makes the description of a type: one or two sentences about what
// the thing is, and the other words that people use for it. An agent finds a type
// with the search of the engine's schema tool, and that is what the search reads
// besides the names.
package about

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// Texts is what a spec has about a type.
type Texts struct {
	Thing  []string // of the schema of the thing, the best first
	Create []string // of the operation that makes one
	Tag    string   // the group that the spec has it in
	OfTag  string   // what the spec says about the group
	// In is what the thing is called and what it is in, from its address, the
	// innermost first: channel, partner namespace. Service is whose it is.
	In      []string
	Service string
}

// Where a description is from.
const (
	FromThing  = "thing"
	FromCreate = "create"
	FromTag    = "tag"
	FromName   = "name" // the spec has nothing that says more than the name
	FromList   = "list" // see words.go
	FromMember = "member"
)

// most is how long the sentences are together, unless the first alone is longer.
const most = 280

// Of is the description of a type, and where its first sentence is from.
func Of(typeName string, t Texts) (text, from string) {
	o := others[typeName]
	text, from = o.sentence, FromList
	if text == "" {
		text, from = t.best(typeName)
	}
	return text + also(o.words), from
}

// Member is the description of a type for one member of a policy, such as
// google_storage_bucket_iam_member.
func Member(typeName string) string {
	_, thing, _ := strings.Cut(strings.TrimSuffix(typeName, "_iam_member"), "_")
	return "Gives one member, such as a user, a group or a service account, access to " + article(spoken(strings.Split(thing, "_"))) +
		" with one role. It leaves the access of others as it is." +
		also(append([]string{"grant", "permission", "IAM binding"}, others[typeName].words...))
}

// also has the other words in sentences that a person can read too. Those that begin
// with "to " are what the thing is for.
func also(words []string) string {
	var names, uses []string
	for _, w := range words {
		if use, ok := strings.CutPrefix(w, "to "); ok {
			uses = append(uses, use)
		} else {
			names = append(names, w)
		}
	}
	text := ""
	if len(names) > 0 {
		text += " Also called " + enumerate(names) + "."
	}
	if len(uses) > 0 {
		text += " Use it to " + enumerate(uses) + "."
	}
	return text
}

func enumerate(words []string) string {
	if len(words) == 1 {
		return words[0]
	}
	return strings.Join(words[:len(words)-1], ", ") + " or " + words[len(words)-1]
}

// best takes the first text that says much. If none does, the first one that says
// anything that the name doesn't.
func (t Texts) best(typeName string) (string, string) {
	known := wordsOf(typeName)
	for _, enough := range []int{3, 1} {
		for _, one := range t.Thing {
			if s := sentences(aboutThing(plain(one)), known, enough); s != "" {
				return s, FromThing
			}
		}
		for _, one := range t.Create {
			if s := sentences(aboutCreate(plain(one)), known, enough); s != "" {
				return s, FromCreate
			}
		}
	}
	if provider, rest, _ := strings.Cut(typeName, "_"); t.Service == "" {
		// The address has no service, so the name of the type says more than it.
		if long := spoken(strings.Split(rest, "_")); len(t.In) == 0 || len(t.In) < 3 && strings.HasSuffix(long, t.In[0]) {
			t.In = []string{long}
		}
		t.Service = providers[provider]
	}
	name := t.name()
	tag := strings.TrimRight(plain(strings.Join(parts(t.Tag), " ")), ".")
	about := sentences(plain(t.OfTag), nil, 3)
	if about != "" && !manages.MatchString(about) && sameWords(tag, typeName) {
		return about, FromTag
	}
	for _, w := range strings.Fields(typeName + " " + name) {
		for k := range wordsOf(w) {
			known[k] = true
		}
	}
	if about != "" && len(name)+len(tag)+len(about) < most {
		return name + " Part of " + tag + ": " + about, FromTag
	}
	if says(tag, known) > 0 {
		return name + " Part of " + tag + ".", FromTag
	}
	return name, FromName
}

var providers = map[string]string{"aws": "AWS", "azure": "Azure", "cloudflare": "Cloudflare", "datadog": "Datadog", "digitalocean": "DigitalOcean",
	"github": "GitHub", "google": "Google Cloud", "kubernetes": "Kubernetes"}

var manages = regexp.MustCompile(`(?i)^(manage|configure|view|create|interact|endpoints|information|operations)\b`)

// name is a sentence from the address alone.
func (t Texts) name() string {
	s := t.In[0]
	for _, in := range t.In[1:min(len(t.In), 3)] {
		s += " of " + article(in)
	}
	if t.Service != "" {
		s += " in " + t.Service
	}
	return upper(article(s)) + "."
}

// word are capitals that are said as a word, such as a NAT gateway.
var word = regexp.MustCompile(`^(NAT|LAN|RAM|RUM|SAML|SCIM|MAC|SAN|SIEM|REST|LUN|MIG|SIM|SIP|NIC|SASL|SCRAM|SAP|MOQ)\b`)

func article(s string) string {
	if s == "" {
		return s
	}
	first, _, _ := strings.Cut(s, " ")
	if first == strings.ToUpper(first) && len(first) > 1 && !word.MatchString(first) { // spelled out, such as an SQL database
		if strings.ContainsRune("AEFHILMNORSX", rune(s[0])) {
			return "an " + s
		}
		return "a " + s
	}
	if low := strings.ToLower(s); strings.ContainsRune("aeiou", rune(low[0])) && !strings.HasPrefix(low, "us") && !strings.HasPrefix(low, "uni") {
		return "an " + s
	}
	return "a " + s
}

func upper(s string) string {
	for i, r := range s {
		return string(unicode.ToUpper(r)) + s[i+len(string(r)):]
	}
	return s
}

// sentences are the first ones of text that are about the thing, if they have at
// least enough words that say something.
func sentences(text string, known map[string]bool, enough int) string {
	all := slices.DeleteFunc(split(text), aside.MatchString)
	for len(all) > 1 && says(all[0], known) == 0 && !its.MatchString(all[1]) {
		all = all[1:] // "A firewall resource."
	}
	out := ""
	for _, s := range all {
		if out != "" && (len(out)+len(s) >= most || says(out, known) >= 12) {
			break
		}
		if out != "" {
			out += " "
		}
		out += upper(s)
	}
	if says(out, known) < enough || strings.Count(out, " ") < 2 {
		return ""
	}
	return out
}

var version = regexp.MustCompile(`^v?\d`)

// says counts the words of s that say something, which known and the words that
// every spec is full of don't.
func says(s string, known map[string]bool) int {
	n := 0
	for w := range wordsOf(s) {
		if !known[w] && !empty[w] && !version.MatchString(w) && !inside(w, known) {
			n++
		}
	}
	return n
}

// inside says whether w is made of words of the name, or a part of one.
func inside(w string, known map[string]bool) bool {
	for k := range known {
		if len(w) > 3 && strings.Contains(k, w) {
			return true
		}
		if rest, ok := strings.CutPrefix(w, k); ok && len(k) > 1 && (known[singular(rest)] || inside(rest, known)) {
			return true
		}
	}
	return false
}

func sameWords(a, typeName string) bool {
	_, rest, _ := strings.Cut(typeName, "_")
	has, want := wordsOf(a), wordsOf(rest)
	if len(has) != len(want) {
		return false
	}
	for w := range want {
		if !has[w] {
			return false
		}
	}
	return true
}
