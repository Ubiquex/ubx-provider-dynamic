// Package specs works out which specifications a provider with many of them is
// made from, and writes that down: a list with the commit that it is from, and
// what isn't used with the reason. cmd/spec-list calls it. A snapshot is made
// from the list, so the same list gives the same snapshot.
package specs

import (
	"bufio"
	"bytes"
	"cmp"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// Repo is a public repository of specifications at one commit. Only the tree is
// fetched, and then the files that are asked for.
type Repo struct {
	Dir, Commit string
	Files       map[string]string // path -> blob
}

// Open fetches the tree of a repository into dir, or uses the clone that is
// there. commit is the one to read, or "" for the newest.
func Open(url, dir, commit string) (*Repo, error) {
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
		for _, args := range [][]string{{"init", "--quiet"}, {"remote", "add", "origin", url}} {
			if _, err := git(dir, nil, args...); err != nil {
				return nil, err
			}
		}
	}
	r := &Repo{Dir: dir, Commit: commit, Files: map[string]string{}}
	if _, err := git(dir, nil, "cat-file", "-e", cmp.Or(commit, "none")+"^{commit}"); err != nil {
		if _, err := git(dir, nil, "fetch", "--quiet", "--no-tags", "--depth=1", "--filter=blob:none", "origin", cmp.Or(commit, "HEAD")); err != nil {
			return nil, err
		}
		head, err := git(dir, nil, "rev-parse", "FETCH_HEAD")
		if err != nil {
			return nil, err
		}
		r.Commit = strings.TrimSpace(string(head))
	}
	tree, err := git(dir, nil, "ls-tree", "-r", "-z", "--full-tree", r.Commit)
	if err != nil {
		return nil, err
	}
	for line := range strings.SplitSeq(strings.TrimSuffix(string(tree), "\x00"), "\x00") {
		meta, path, _ := strings.Cut(line, "\t")
		if f := strings.Fields(meta); len(f) == 3 && f[1] == "blob" {
			r.Files[path] = f[2]
		}
	}
	return r, nil
}

// Read calls f with each of the files. They are fetched together, because one
// request for each would take hours.
func (r *Repo) Read(paths []string, f func(path string, raw []byte) error) error {
	blobs := make([]string, len(paths))
	for i, p := range paths {
		if blobs[i] = r.Files[p]; blobs[i] == "" {
			return fmt.Errorf("%s isn't in the repository at %s", p, r.Commit)
		}
	}
	if err := r.fetch(blobs); err != nil {
		return err
	}
	cmd := exec.Command("git", "-C", r.Dir, "cat-file", "--batch", "--buffer")
	cmd.Stdin = strings.NewReader(strings.Join(blobs, "\n") + "\n")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	defer cmd.Wait()
	in := bufio.NewReaderSize(out, 1<<20)
	for _, p := range paths {
		head, err := in.ReadString('\n')
		if err != nil {
			return fmt.Errorf("%s: %w %s", p, err, stderr.String())
		}
		fields := strings.Fields(head)
		if len(fields) != 3 {
			return fmt.Errorf("%s: %s", p, head)
		}
		n, err := strconv.Atoi(fields[2])
		if err != nil {
			return fmt.Errorf("%s: %s", p, head)
		}
		raw := make([]byte, n+1)
		if _, err := io.ReadFull(in, raw); err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
		if err := f(p, raw[:n]); err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
	}
	return nil
}

// fetch gets the blobs that aren't there yet.
func (r *Repo) fetch(blobs []string) error {
	want := slices.Compact(slices.Sorted(slices.Values(blobs)))
	have, err := git(r.Dir, nil, "cat-file", "--batch-all-objects", "--batch-check=%(objectname)", "--unordered")
	if err != nil {
		return err
	}
	there := map[string]bool{}
	for line := range strings.Lines(string(have)) {
		there[strings.TrimSpace(line)] = true
	}
	want = slices.DeleteFunc(want, func(b string) bool { return there[b] })
	if len(want) == 0 {
		return nil
	}
	_, err = git(r.Dir, strings.NewReader(strings.Join(want, "\n")+"\n"), "-c", "fetch.negotiationAlgorithm=noop",
		"fetch", "--quiet", "--no-tags", "--no-write-fetch-head", "--recurse-submodules=no", "--filter=blob:none", "--stdin", "origin")
	return err
}

func git(dir string, in io.Reader, args ...string) ([]byte, error) {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Stdin = in
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}
