package main

import (
	"regexp"
	"testing"
	"time"
)

// A version as ubx takes it: an exact one of semver, without build metadata, and
// without a part that is a number with a zero in front.
var exact = regexp.MustCompile(`^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)-(0|[1-9]\d*|\d*[A-Za-z-][0-9A-Za-z-]*)(\.(0|[1-9]\d*|\d*[A-Za-z-][0-9A-Za-z-]*))*$`)

func TestVersionOf(t *testing.T) {
	now := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)
	for _, c := range []struct {
		commit  string
		changed bool
		want    string
	}{
		{"e53bc5316178aaaaaaaaaaaaaaaaaaaaaaaaaaaa", false, "0.0.0-local-e53bc5316178"},
		{"0123456789012222222222222222222222222222", false, "0.0.0-local-012345678901"},
		{"0123456789012222222222222222222222222222", true, "0.0.0-local-012345678901-changed-20260203040506"},
	} {
		if got := versionOf(c.commit, c.changed, now); got != c.want || !exact.MatchString(got) {
			t.Errorf("got %s, want %s", got, c.want)
		}
	}
}

func TestWithVersion(t *testing.T) {
	got, err := withVersion([]byte("{\n  \"provider\": \"aws\",\n  \"version\": \"5.0.0\",\n  \"members\": [\n    \"version\"\n  ]\n}"), "0.0.0-local-a")
	if want := "{\n  \"provider\": \"aws\",\n  \"version\": \"0.0.0-local-a\",\n  \"members\": [\n    \"version\"\n  ]\n}"; err != nil || string(got) != want {
		t.Errorf("got %s, %v", got, err)
	}
	if _, err := withVersion([]byte("{}"), "0.0.0-local-a"); err == nil {
		t.Error("a manifest without a version is taken")
	}
}

func TestQuoted(t *testing.T) {
	if got := quoted("/Users/a b/it's"); got != `'/Users/a b/it'\''s'` {
		t.Errorf("got %s", got)
	}
}
