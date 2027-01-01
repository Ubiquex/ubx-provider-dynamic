// Command local-mirror puts the program for this computer and the snapshots of all
// eight providers into a directory that ubx can take them from, before anything of
// them is published:
//
//	go run ./cmd/local-mirror <dir>
//
// It needs Go and git, and docs/local-directory.md says how to use it with ubx. The
// snapshots are made from internal/specs, after the published ones, like the ones
// that the tests use, and have to have the same digests.
package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/ubiquex/ubx-provider-dynamic/internal/published"
)

func main() {
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: go run ./cmd/local-mirror <dir>")
	}
	flag.Parse()
	if flag.NArg() != 1 {
		flag.Usage()
		os.Exit(2)
	}
	if err := run(flag.Arg(0)); err != nil {
		fmt.Fprintln(os.Stderr, "local-mirror:", err)
		os.Exit(1)
	}
}

func run(dir string) error {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	mod, err := output("", "go", "env", "GOMOD")
	if err != nil {
		return err
	}
	repo := filepath.Dir(mod)
	if _, err := os.Stat(filepath.Join(repo, "cmd", "local-mirror")); err != nil {
		return errors.New("call it in a checkout of ubx-provider-dynamic")
	}
	commit, err := output(repo, "git", "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	changes, err := output(repo, "git", "status", "--porcelain")
	if err != nil {
		return err
	}
	version := versionOf(commit, changes != "", time.Now())
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	// Everything is made here first, so that what is in its place is whole.
	work, err := os.MkdirTemp(dir, "making-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)

	platform := runtime.GOOS + "_" + runtime.GOARCH
	program := filepath.Join(dir, "programs", version, platform, "ubx-provider-dynamic")
	if _, err := os.Stat(program); err != nil {
		made := filepath.Join(work, "ubx-provider-dynamic")
		build := exec.Command("go", "build", "-o", made,
			"-ldflags", "-X github.com/ubiquex/ubx-provider-dynamic/internal/snapshot.BinaryVersion="+version, "./cmd/ubx-provider-dynamic")
		build.Dir, build.Env = repo, append(os.Environ(), "CGO_ENABLED=0")
		if err := quiet(build); err != nil {
			return err
		}
		if err := put(made, program); err != nil {
			return err
		}
	}
	fmt.Fprintf(os.Stderr, "the program for %s\n", platform)

	all := published.All()
	errs := make([]error, len(all))
	slots := make(chan struct{}, 4) // Azure and Google need more than a gigabyte each
	var wg sync.WaitGroup
	for i, s := range all {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			to := filepath.Join(dir, "schemas", "ubiquex", s.Name, version)
			if _, err := os.Stat(to); err != nil {
				if errs[i] = snapshot(repo, work, program, version, to, s, changes != ""); errs[i] != nil {
					errs[i] = fmt.Errorf("%s: %w", s.Name, errs[i])
					return
				}
			}
			fmt.Fprintln(os.Stderr, s.Name)
		})
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "\nAll of them have the version %s. Set these for ubx:\n\n", version)
	fmt.Printf("export UBX_SCHEMA_MIRROR=%s\n", quoted(filepath.Join(dir, "schemas")))
	fmt.Printf("export UBX_DYNAMIC_PROVIDER_MIRROR=%s\n", quoted(filepath.Join(dir, "programs")))
	return nil
}

// versionOf is the version of everything that is made from a commit. It is a
// pre-release of 0.0.0, and nothing is published as that: ubx doesn't choose it
// unless it is asked for, and doesn't look for a newer program, because there is none
// with the major version 0. With changes that aren't committed it is another one each time,
// because ubx takes a version for always the same.
func versionOf(commit string, changed bool, now time.Time) string {
	v := "0.0.0-local-" + commit[:12]
	if changed {
		v += "-changed-" + now.UTC().Format("20060102150405")
	}
	return v
}

// snapshot makes one after the published one, which has the address of the API.
func snapshot(repo, work, program, version, to string, s published.Snapshot, changed bool) error {
	before, made := filepath.Join(work, s.Name), filepath.Join(work, s.Name+"-made")
	if err := quiet(exec.Command("git", "-c", "advice.detachedHead=false", "clone", "--quiet", "--depth", "1", "--branch", s.Version,
		"https://github.com/Ubiquex/ubx-schema-"+s.Name, before)); err != nil {
		return err
	}
	if got, err := output(before, "git", "rev-parse", "HEAD"); err != nil {
		return err
	} else if got != s.Commit { // a tag can be moved
		return fmt.Errorf("the tag %s is at %s now, and internal/published/snapshots.txt has %s", s.Version, got, s.Commit)
	}
	defer os.RemoveAll(before)
	generate := exec.Command(program, "--generate-snapshot-group", made, "--group-repo-name", s.Name,
		"--group-list", filepath.Join(repo, "internal", "specs"), "--prev-snapshot", before)
	if err := quiet(generate); err != nil {
		return err
	}
	got, err := published.Digest(made)
	if err != nil {
		return err
	}
	if got != s.Made && !changed {
		return fmt.Errorf("the digest is %s, and internal/published/snapshots.txt has %s", got, s.Made)
	}
	manifest := filepath.Join(made, "manifest.json")
	text, err := os.ReadFile(manifest)
	if err != nil {
		return err
	}
	if text, err = withVersion(text, version); err != nil {
		return err
	}
	if err := os.WriteFile(manifest, text, 0o644); err != nil {
		return err
	}
	return put(made, to)
}

var versionLine = regexp.MustCompile(`(?m)^(  "version": ")[^"]*(",)$`)

// withVersion is a manifest with another version of the snapshot.
func withVersion(manifest []byte, version string) ([]byte, error) {
	if n := len(versionLine.FindAll(manifest, -1)); n != 1 {
		return nil, fmt.Errorf("the manifest has %d versions", n)
	}
	return versionLine.ReplaceAll(manifest, []byte("${1}"+version+"${2}")), nil
}

func put(from, to string) error {
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return err
	}
	return os.Rename(from, to)
}

// quoted is a path as a shell takes it.
func quoted(path string) string {
	return "'" + strings.ReplaceAll(path, "'", `'\''`) + "'"
}

func quiet(cmd *exec.Cmd) error {
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%s: %w\n%s", strings.Join(cmd.Args, " "), err, out)
	}
	return nil
}

func output(dir, name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	var errs bytes.Buffer
	cmd.Stderr = &errs
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("%s: %w\n%s", strings.Join(cmd.Args, " "), err, errs.String())
	}
	return strings.TrimSpace(string(out)), nil
}
