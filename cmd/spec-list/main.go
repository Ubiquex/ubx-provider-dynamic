// Command spec-list works out which specifications a provider is made from, and
// writes internal/specs/<provider>.txt and <provider>-left-out.txt.
//
//	go run ./cmd/spec-list azure                  the newest commit of the public repository, or google
//	go run ./cmd/spec-list -commit <sha> azure    that one again
//
//	go run ./cmd/spec-list cloudflare             the newest commit for one of the other six, in sources.txt
//
//	go run ./cmd/spec-list digest <dir>           the digest of a snapshot, for snapshots.txt
//
// It prints what is another than before, first what goes away. Nothing is
// published by it.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/ubiquex/ubx-provider-dynamic/internal/published"
	"github.com/ubiquex/ubx-provider-dynamic/internal/specs"
)

func main() {
	commit := flag.String("commit", "", "the commit to read. The newest, if it isn't there")
	dir := flag.String("dir", filepath.Join("internal", "specs"), "where the lists are")
	clone := flag.String("clone", "", "where the clone of the public repository is, or is to be. A folder in the cache of the user, if it isn't there")
	flag.Parse()
	if flag.Arg(0) == "digest" {
		got, err := published.Digest(flag.Arg(1))
		if err != nil {
			fmt.Fprintln(os.Stderr, "spec-list:", err)
			os.Exit(1)
		}
		fmt.Println(got)
		return
	}
	if err := run(flag.Arg(0), *dir, *clone, *commit); err != nil {
		fmt.Fprintln(os.Stderr, "spec-list:", err)
		os.Exit(1)
	}
}

func run(provider, dir, clone, commit string) error {
	url, work := specs.AzureURL, specs.Azure
	switch provider {
	case "azure":
	case "google":
		url, work = specs.GoogleURL, specs.Google
	default:
		return specs.Newest(dir, provider)
	}
	if clone == "" {
		cache, err := os.UserCacheDir()
		if err != nil {
			return err
		}
		clone = filepath.Join(cache, "ubx-spec-list", provider)
	}
	file := func(end string) string { return filepath.Join(dir, provider+end+".txt") }
	text, err := os.ReadFile(file("-rules"))
	if err != nil {
		return err
	}
	rules, err := specs.ParseRules(string(text))
	if err != nil {
		return fmt.Errorf("%s: %w", file("-rules"), err)
	}
	before := &specs.List{}
	if text, err := os.ReadFile(file("")); err == nil {
		if before, err = specs.Parse(string(text)); err != nil {
			return fmt.Errorf("%s: %w", file(""), err)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	repo, err := specs.Open(url, clone, commit)
	if err != nil {
		return err
	}
	list, left, err := work(repo, before, rules)
	if err != nil {
		return err
	}
	for _, line := range specs.Changes(before, list, left) {
		fmt.Println(line)
	}
	if err := os.WriteFile(file(""), list.Text(provider, left), 0o644); err != nil {
		return err
	}
	return os.WriteFile(file("-left-out"), specs.LeftText(provider, left), 0o644)
}
