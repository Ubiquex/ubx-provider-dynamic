package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ubiquex/ubx-provider-dynamic/internal/config"
	"github.com/ubiquex/ubx-provider-dynamic/internal/discoverydoc"
	"github.com/ubiquex/ubx-provider-dynamic/internal/fetchcache"
	"github.com/ubiquex/ubx-provider-dynamic/internal/openapi"
	"github.com/ubiquex/ubx-provider-dynamic/internal/snapshot"
	"github.com/ubiquex/ubx-provider-dynamic/internal/specs"
)

// generateGroupMembersFromList makes the members from a list of cmd/spec-list.
// The list has the commit, so the same list gives the same members. A member of
// before keeps its settings, and a new one gets what the others have.
func generateGroupMembersFromList(dir, provider string, prev *snapshot.Snapshot) (map[string]*snapshot.MemberSnapshot, map[string]snapshot.ChangeLevel, error) {
	if prev == nil {
		return nil, nil, fmt.Errorf("--group-list needs --prev-snapshot")
	}
	list, left, err := specs.Load(dir, provider)
	if err != nil {
		return nil, nil, err
	}
	switch provider {
	case "azure":
		return azureMembers(list, left, prev)
	case "google":
		return googleMembers(list, prev)
	}
	return nil, nil, fmt.Errorf("--group-list knows how azure and google are made, and not %s", provider)
}

func azureMembers(list *specs.List, left []specs.Left, prev *snapshot.Snapshot) (map[string]*snapshot.MemberSnapshot, map[string]snapshot.ChangeLevel, error) {
	files := &files{got: map[string]*file{}}

	// Every spec is read before the first member is made, because which paths a
	// spec is used for depends on the others.
	paths := make([][]string, len(list.Specs))
	if err := each(len(list.Specs), 16, func(i int) error {
		raw, err := files.read(list.AzureFile(list.Specs[i].Path))
		if err != nil {
			return err
		}
		var doc struct {
			Paths map[string]json.RawMessage `json:"paths"`
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			return fmt.Errorf("%s: %w", list.Specs[i].Path, err)
		}
		for p := range doc.Paths {
			paths[i] = append(paths[i], p)
		}
		return nil
	}); err != nil {
		return nil, nil, err
	}
	of := map[string][]string{}
	for i, s := range list.Specs {
		of[s.Path] = paths[i]
	}
	keep := list.Keep(left, of)

	usual := config.Provider{SchemaSource: config.SchemaSourceOpenAPI}
	for _, m := range prev.Members {
		usual.BaseURL, usual.Auth, usual.Retry, usual.Timeouts = m.BaseURL, m.Auth, m.Retry, m.Timeouts
		break // all of Azure is at one address
	}
	var mu sync.Mutex
	members, levels := map[string]*snapshot.MemberSnapshot{}, map[string]snapshot.ChangeLevel{}
	err := each(len(list.Specs), runtime.NumCPU(), func(i int) error {
		s := list.Specs[i]
		url := list.AzureFile(s.Path)
		raw, doc, err := openapi.LoadPart(url, files.read, func(p string) bool { return keep(s.Path, p) })
		if err != nil {
			return fmt.Errorf("member %q: %w", s.Name, err)
		}
		cfg := usual
		if before := prev.Members[s.Name]; before != nil {
			cfg.BaseURL, cfg.Auth, cfg.Retry, cfg.Timeouts, cfg.Resources = before.BaseURL, before.Auth, before.Retry, before.Timeouts, before.Resources
		}
		cfg.Name, cfg.SchemaURL = s.Name, url
		modes, names := snapshot.ExpandMemberModes(s.Name, cfg)
		for i, mode := range modes {
			member, schemas, level, err := snapshot.OpenAPIMember(names[i], s.Name, url, raw, doc, mode, cfg, prev.Members[names[i]])
			if err != nil {
				return fmt.Errorf("member %q: %w", names[i], err)
			}
			// A member with nothing in it isn't needed. One with a thing that isn't
			// offered is, because it says why.
			if len(schemas) == 0 && prev.Members[names[i]] == nil && (mode == snapshot.ModeDataSource || len(s.Things) == 0) {
				continue
			}
			mu.Lock()
			members[names[i]], levels[names[i]] = member, level
			mu.Unlock()
		}
		return nil
	})
	return members, levels, err
}

// googleMembers makes a member of each document. One that Google's repository
// doesn't have is the one of the last snapshot again.
func googleMembers(list *specs.List, prev *snapshot.Snapshot) (map[string]*snapshot.MemberSnapshot, map[string]snapshot.ChangeLevel, error) {
	files := &files{got: map[string]*file{}}
	var mu sync.Mutex
	members, levels := map[string]*snapshot.MemberSnapshot{}, map[string]snapshot.ChangeLevel{}
	err := each(len(list.Specs), 2*runtime.NumCPU(), func(i int) error {
		s := list.Specs[i]
		before := prev.Members[s.Name]
		url, raw := list.GoogleFile(s.Path), []byte(nil)
		var err error
		switch {
		case s.Path != specs.Published:
			raw, err = files.read(url)
		case before == nil:
			err = errors.New("there is no published document")
		default:
			url, raw = before.SchemaURL, before.RawSpec
		}
		doc := &discoverydoc.Document{}
		if err == nil {
			err = json.Unmarshal(raw, doc)
		}
		if err != nil {
			return fmt.Errorf("member %q: %w", s.Name, err)
		}
		cfg := config.Provider{Name: s.Name, SchemaSource: config.SchemaSourceDiscoveryDoc, SchemaURL: url, BaseURL: strings.TrimSuffix(doc.RootURL+doc.ServicePath, "/")}
		qualifier := ""
		if before != nil {
			cfg.BaseURL, cfg.Auth, cfg.Retry, cfg.Timeouts, cfg.Resources, qualifier = before.BaseURL, before.Auth, before.Retry, before.Timeouts, before.Resources, before.VersionQualifier
		} else if api := "google_" + strings.ToLower(doc.Name); s.Name != api {
			qualifier = strings.TrimPrefix(s.Name, api+"_")
		}
		modes, names := snapshot.ExpandMemberModes(s.Name, cfg)
		for i, mode := range modes {
			member, _, level, err := snapshot.DiscoveryDocMember(names[i], s.Name, url, qualifier, doc, mode, cfg, prev.Members[names[i]])
			if err != nil {
				return fmt.Errorf("member %q: %w", names[i], err)
			}
			mu.Lock()
			members[names[i]], levels[names[i]] = member, level
			mu.Unlock()
		}
		return nil
	})
	return members, levels, err
}

// each calls f for 0 to n-1, several at once, and gives all the errors.
func each(n, atOnce int, f func(int) error) error {
	errs := make([]error, n)
	var wg sync.WaitGroup
	free := make(chan struct{}, atOnce)
	for i := range n {
		wg.Add(1)
		free <- struct{}{}
		go func() {
			defer func() { <-free; wg.Done() }()
			errs[i] = f(i)
		}()
	}
	wg.Wait()
	return errors.Join(errs...)
}

// files fetches every address once.
type files struct {
	mu  sync.Mutex
	got map[string]*file
}

type file struct {
	once sync.Once
	raw  []byte
	err  error
}

func (f *files) read(url string) ([]byte, error) {
	f.mu.Lock()
	one := f.got[url]
	if one == nil {
		one = &file{}
		f.got[url] = one
	}
	f.mu.Unlock()
	one.once.Do(func() {
		one.raw, one.err = fetchcache.Get(url, download)
		one.raw = []byte(strings.TrimPrefix(string(one.raw), "\ufeff"))
	})
	return slices.Clone(one.raw), one.err
}

var client = &http.Client{Timeout: time.Minute}

// download tries again when the server is busy, because there are hundreds of
// files, and one that is missing would stop everything.
func download(url string) ([]byte, error) {
	var err error
	for wait := time.Second; wait < 40*time.Second; wait *= 2 {
		var resp *http.Response
		if resp, err = client.Get(url); err == nil {
			raw, readErr := io.ReadAll(resp.Body)
			resp.Body.Close()
			switch {
			case resp.StatusCode == http.StatusOK && readErr == nil:
				return raw, nil
			case resp.StatusCode == http.StatusOK:
				err = readErr
			default:
				err = fmt.Errorf("%s: %s", url, resp.Status)
			}
			if resp.StatusCode < 500 && resp.StatusCode != http.StatusTooManyRequests && resp.StatusCode != http.StatusOK {
				return nil, err
			}
		}
		fmt.Fprintf(os.Stderr, "ubx-provider-dynamic: %v, again in %s\n", err, wait)
		time.Sleep(wait)
	}
	return nil, err
}
