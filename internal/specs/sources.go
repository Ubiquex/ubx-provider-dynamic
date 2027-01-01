package specs

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/ubiquex/ubx-provider-dynamic/internal/openapi"
)

// Source is where a member of the other six providers is from. They have one spec,
// or two, and nobody has to choose, so there is no list of things.
type Source struct {
	Member string
	// Live is the address of the newest spec, and the one that is in the snapshot.
	Live string
	// At is the commit of the spec that a snapshot is made from here. AWS has its
	// schemas only as a zip without a version, so At is the name of a copy in this folder.
	At string
	// Redocly is that the spec is in many files, which Redocly puts together.
	Redocly bool
}

const (
	sourcesFile = "sources.txt"
	sourcesHead = `# Where the specs of the other providers are, and which ones a snapshot is made from here: the member, the address of the
# newest spec, the commit, and "redocly" for one in many files. AWS has no commits, so a copy of its zip is here.
# go run ./cmd/spec-list <provider> writes the newest commit, or the newest zip.
`
)

// Fixed is where the spec is read. It is always the same one.
func (s Source) Fixed(dir string) string {
	if repository, _, path, ok := openapi.OnGitHub(s.Live); ok {
		return strings.Replace(repository, "https://github.com/", "https://raw.githubusercontent.com/", 1) + "/" + s.At + "/" + path
	}
	return filepath.Join(dir, s.At)
}

// Sources reads the sources of a folder with lists.
func Sources(dir string) ([]Source, error) {
	text, err := os.ReadFile(filepath.Join(dir, sourcesFile))
	if err != nil {
		return nil, err
	}
	var out []Source
	for line := range strings.Lines(string(text)) {
		line = strings.TrimSuffix(line, "\n")
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.Split(line, "\t")
		if len(f) < 3 || len(f) > 4 || len(f) == 4 && f[3] != "redocly" {
			return nil, fmt.Errorf("%s: %q isn't a member, an address and a commit", sourcesFile, line)
		}
		out = append(out, Source{Member: f[0], Live: f[1], At: f[2], Redocly: len(f) == 4})
	}
	return out, nil
}

// Of are the sources of one provider. Datadog's are datadog and datadog_v2.
func Of(all []Source, provider string) map[string]Source {
	out := map[string]Source{}
	for _, s := range all {
		if s.Member == provider || strings.HasPrefix(s.Member, provider+"_") {
			out[s.Member] = s
		}
	}
	return out
}

// Newest writes down the newest spec of each member of a provider.
func Newest(dir, provider string) error {
	all, err := Sources(dir)
	if err != nil {
		return err
	}
	if len(Of(all, provider)) == 0 {
		return fmt.Errorf("%s has no %q", sourcesFile, provider)
	}
	out := bytes.NewBufferString(sourcesHead)
	for _, s := range all {
		if Of([]Source{s}, provider)[s.Member] == s {
			if repository, branch, _, ok := openapi.OnGitHub(s.Live); ok {
				s.At, err = commitOf(repository, branch)
			} else {
				err = copyOf(s.Live, s.Fixed(dir))
			}
			if err != nil {
				return fmt.Errorf("%s: %w", s.Member, err)
			}
		}
		f := []string{s.Member, s.Live, s.At}
		if s.Redocly {
			f = append(f, "redocly")
		}
		out.WriteString(strings.Join(f, "\t") + "\n")
	}
	return os.WriteFile(filepath.Join(dir, sourcesFile), out.Bytes(), 0o644)
}

func commitOf(repository, branch string) (string, error) {
	out, err := git(".", nil, "ls-remote", "--exit-code", repository, "refs/heads/"+branch)
	if err != nil {
		return "", err
	}
	return strings.Fields(string(out))[0], nil
}

func copyOf(url, to string) error {
	resp, err := http.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s answers with %s", url, resp.Status)
	}
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	return os.WriteFile(to, data, 0o644)
}
