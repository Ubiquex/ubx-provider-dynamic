package specs

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/ubiquex/ubx-provider-dynamic/internal/discoverydoc"
	"github.com/ubiquex/ubx-provider-dynamic/internal/typename"
)

// GoogleURL is where Google writes down every day what its APIs answer when they
// are asked for their documents.
const GoogleURL = "https://github.com/googleapis/discovery-artifact-manager"

const documentsOfGoogle = "discoveries/"

// GoogleFile is the address of a document at the commit of the list.
func (l *List) GoogleFile(path string) string {
	return "https://raw.githubusercontent.com/googleapis/discovery-artifact-manager/" + l.Commit + "/" + path
}

// document is one version of an API of Google.
type document struct {
	path, api, version string
	things             []Thing
	rule               *Rule
}

// Google works out the list from the documents and from the rules.
//
// It is another rule than Azure's. The version is in the address of a thing
// there, and in the name of many types, so a newer one is another thing. What is
// used stays. A document is new here if a rule says that it is infrastructure,
// because no document says that of itself.
func Google(r *Repo, before *List, rules []Rule) (*List, []Left, error) {
	docs := map[string]*document{}
	for path := range r.Files {
		name, ok := strings.CutPrefix(path, documentsOfGoogle)
		if api, version, two := strings.Cut(strings.TrimSuffix(name, ".json"), "."); ok && two {
			docs[path] = &document{path: path, api: api, version: version}
		}
	}
	for i, rule := range rules {
		some := false
		for _, d := range docs {
			if rule.At == d.api+"."+d.version || rule.At == d.api && d.rule == nil {
				d.rule, some = &rules[i], true
			}
		}
		if !some {
			return nil, nil, fmt.Errorf("there is a rule for %s, and no document of that name", rule.At)
		}
	}
	list := &List{Commit: r.Commit, Things: len(docs)}
	paths := slices.Sorted(maps.Keys(docs))
	bad := map[string]error{} // a document that the provider can't read is only bad if it is used
	if err := r.Read(paths, func(path string, raw []byte) error {
		docs[path].things, bad[path] = thingsOfGoogle(raw)
		return nil
	}); err != nil {
		return nil, nil, err
	}

	used, api := map[string]bool{}, map[string]bool{}
	for _, s := range before.Specs {
		if s.Path != Published && docs[s.Path] == nil {
			// It is in the snapshot of before, and that is where it stays.
			s.Path = Published
		}
		if d := docs[s.Path]; d != nil {
			if len(d.things) == 0 && bad[s.Path] == nil {
				continue
			}
			used[s.Path], api[d.api], s.Things = true, true, d.things
		}
		list.Specs = append(list.Specs, s)
	}
	names := map[string]bool{}
	for _, s := range list.Specs {
		names[s.Name] = true
	}
	for _, path := range paths {
		d := docs[path]
		if used[path] || d.rule == nil || d.rule.Reason != Keep {
			continue
		}
		if len(d.things) == 0 && bad[path] == nil {
			return nil, nil, fmt.Errorf("there is a rule to keep %s.%s, and nothing in it can be made, read and deleted", d.api, d.version)
		}
		name := "google_" + strings.ToLower(d.api)
		if names[name] {
			name += "_" + strings.ToLower(d.version)
		}
		names[name], used[path], api[d.api] = true, true, true
		list.Specs = append(list.Specs, Spec{Name: name, Path: path, Things: d.things})
	}
	slices.SortFunc(list.Specs, func(a, b Spec) int { return cmp.Compare(a.Name, b.Name) })

	has := map[string]bool{}
	for _, path := range slices.Sorted(maps.Keys(used)) {
		if bad[path] != nil {
			return nil, nil, fmt.Errorf("%s: %w", path, bad[path])
		}
		for _, t := range docs[path].things {
			has[docs[path].plain(t.Address)] = true
		}
	}
	var left []Left
	for _, path := range paths {
		d := docs[path]
		if used[path] {
			continue
		}
		reason := New
		more := slices.ContainsFunc(d.things, func(t Thing) bool { return !has[d.plain(t.Address)] })
		switch {
		case d.rule != nil:
			reason = d.rule.Reason
		case bad[path] != nil:
		case len(d.things) == 0:
			reason = Nothing
		case api[d.api] && more:
			reason = OnlyThere
		case api[d.api]:
			reason = OtherOne
		}
		left = append(left, Left{d.api + "." + d.version, reason, fmt.Sprintf("%d things", len(d.things))})
	}
	return list, left, nil
}

// plain is an address without the version, for comparing two versions of an API.
func (d *document) plain(address string) string {
	return d.api + strings.Replace(strings.TrimPrefix(address, "//"), "/"+d.version+"/", "/", 1)
}

// thingsOfGoogle are the things that a document can make, read and delete, as the
// provider reads it, and the policies in it. One member of a policy is such a thing,
// also where the thing with the policy is none.
func thingsOfGoogle(raw []byte) ([]Thing, error) {
	var doc discoverydoc.Document
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	is, err := doc.OpenAPI()
	if err != nil {
		return nil, err
	}
	var out []Thing
	for _, path := range discoverydoc.Policies(is) {
		out = append(out, Thing{Address: discoverydoc.At(is) + typename.Address(path), Methods: []string{"get", "put"}})
	}
	for _, path := range slices.Sorted(maps.Keys(is.Paths.Map())) {
		item := is.Paths.Value(path)
		if item.Get == nil || item.Delete == nil {
			continue
		}
		t := Thing{Address: discoverydoc.At(is) + typename.Address(path)}
		makes := item.Put
		if at := is.Paths.Value(path[:strings.LastIndex(path, "/")]); at != nil && at.Post != nil {
			makes = at.Post
			t.Methods = append(t.Methods, "post")
		}
		for method := range item.Operations() {
			t.Methods = append(t.Methods, strings.ToLower(method))
		}
		slices.Sort(t.Methods)
		if makes == nil {
			continue // what nothing makes is in the paths of the snapshot, and counted there
		}
		if makes.RequestBody != nil {
			for _, media := range makes.RequestBody.Value.Content {
				if media.Schema != nil && media.Schema.Value != nil {
					t.Required = slices.Clone(media.Schema.Value.Required)
				}
			}
		}
		out = append(out, t)
	}
	return out, nil
}
