package specs

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/ubiquex/ubx-provider-dynamic/internal/typename"
)

// AzureURL is where Azure publishes its specifications.
const AzureURL = "https://github.com/Azure/azure-rest-api-specs"

// AzureFile is the address of one file at the commit of the list. A branch would
// give another file next week.
func (l *List) AzureFile(path string) string {
	return "https://raw.githubusercontent.com/Azure/azure-rest-api-specs/" + l.Commit + "/" + path
}

// Keep says which paths a spec is used for, when paths has the ones of every spec
// of the list: the ones that no newer spec of the list has, without the things
// that are left out.
func (l *List) Keep(left []Left, paths map[string][]string) func(spec, path string) bool {
	owner, out := map[string]*spec{}, map[string]bool{}
	for _, s := range l.Specs {
		at := azureSpec(s.Path)
		for _, p := range paths[s.Path] {
			if had := owner[key(p)]; had == nil || newer(at, had) > 0 {
				owner[key(p)] = at
			}
		}
	}
	for _, one := range left {
		out[strings.ToLower(one.Address)] = true
	}
	return func(spec, path string) bool { return owner[key(path)].path == spec && !out[key(path)] }
}

// spec is one file of Azure's repository.
type spec struct {
	path    string
	service string // the folders in front of the version
	version string
	file    string // what is behind the version
	stable  bool
	paths   map[string]operations // by address
	doc     map[string]any        // only while it is read
}

// operations is a path as the file writes it, and its methods.
type operations struct {
	path    string
	methods []string
}

func (o operations) has(method string) bool { return slices.Contains(o.methods, method) }

// thing is that something can be read and deleted there. What creates it is a
// question for the provider, which says so for each path.
func (o operations) thing() bool { return o.has("get") && o.has("delete") }

var azureFile = regexp.MustCompile(`^(specification/.+)/(stable|preview)/([^/]+)/(.+\.json)$`)

// azureSpec is the file at a path, if it can have things of the Resource
// Manager. The rest are the examples, the parts that files share, and the APIs of
// single services, which have an address of their own.
func azureSpec(p string) *spec {
	m := azureFile.FindStringSubmatch(p)
	if m == nil || !strings.Contains(p, "/resource-manager/") || strings.Contains(p, "/examples/") {
		return nil
	}
	return &spec{path: p, service: m[1], version: m[3], file: m[4], stable: m[2] == "stable"}
}

// newer is the order of the specs that have an address: the version, and then
// the path, so that it is always the same one.
func newer(a, b *spec) int {
	return cmp.Or(cmp.Compare(a.version, b.version), cmp.Compare(a.path, b.path))
}

// key is an address to compare. Azure doesn't care about capitals.
func key(p string) string { return strings.ToLower(typename.Address(p)) }

// read has the paths of a document.
func (s *spec) read(raw []byte) error {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(bom(raw), &doc); err != nil {
		return err
	}
	s.paths = map[string]operations{}
	// x-ms-paths has the ones with a query in the path. The provider doesn't read
	// them, and neither does this.
	var paths map[string]map[string]json.RawMessage
	if raw := doc["paths"]; raw != nil {
		if err := json.Unmarshal(raw, &paths); err != nil {
			return err
		}
	}
	for _, p := range slices.Sorted(maps.Keys(paths)) {
		o := operations{path: p}
		for _, m := range []string{"get", "put", "post", "patch", "delete"} {
			if paths[p][m] != nil {
				o.methods = append(o.methods, m)
			}
		}
		s.paths[key(p)] = o
	}
	return nil
}

func bom(raw []byte) []byte { return []byte(strings.TrimPrefix(string(raw), "\ufeff")) }

// Azure works out the list from the repository. before is the list there is,
// from which the specs keep their names, and rules are what a person has
// decided.
func Azure(r *Repo, before *List, rules []Rule) (*List, []Left, error) {
	var all []*spec
	for _, p := range slices.Sorted(maps.Keys(r.Files)) {
		if s := azureSpec(p); s != nil {
			all = append(all, s)
		}
	}
	paths := make([]string, len(all))
	for i, s := range all {
		paths[i] = s.path
	}
	i := 0
	if err := r.Read(paths, func(_ string, raw []byte) error { i++; return all[i-1].read(raw) }); err != nil {
		return nil, nil, err
	}

	c := choose(all, rules)
	list := &List{Commit: r.Commit, Things: len(c.things)}
	names := newNames(before)
	docs := documents{repo: r, read: map[string]map[string]any{}}
	if err := docs.load(c.used); err != nil {
		return nil, nil, err
	}
	for _, s := range c.used {
		one := Spec{Name: names.of(s), Path: s.path}
		for _, address := range slices.Sorted(maps.Keys(s.paths)) {
			if c.owner[address] != s || !s.paths[address].thing() || c.left[address].Reason != "" {
				continue
			}
			t := Thing{Address: typename.Address(s.paths[address].path), Older: c.last[s.service] != s.version}
			t.Methods = s.paths[address].methods
			var err error
			if t.Required, err = docs.required(s, s.paths[address]); err != nil {
				return nil, nil, fmt.Errorf("%s: %s: %w", s.path, address, err)
			}
			one.Things = append(one.Things, t)
		}
		list.Specs = append(list.Specs, one)
	}
	slices.SortFunc(list.Specs, func(a, b Spec) int { return cmp.Compare(a.Name, b.Name) })
	left := slices.SortedFunc(maps.Values(c.left), func(a, b Left) int {
		return cmp.Or(cmp.Compare(a.Reason, b.Reason), cmp.Compare(a.Address, b.Address))
	})
	return list, left, nil
}

type choice struct {
	things map[string]bool   // every address that some spec can read and delete
	owner  map[string]*spec  // the newest stable spec with an address
	last   map[string]string // the newest stable version of a service
	left   map[string]Left   // the things that aren't used
	used   []*spec
}

// choose decides which spec has an address: the newest stable one. The newest
// folder isn't enough, because Azure puts only the files into it that have
// changed.
func choose(all []*spec, rules []Rule) *choice {
	c := &choice{things: map[string]bool{}, owner: map[string]*spec{}, last: map[string]string{}, left: map[string]Left{}}
	lastFile := map[string]*spec{} // a file of a service -> its newest version
	preview := map[string]*spec{}
	for _, s := range all {
		for address, o := range s.paths {
			c.things[address] = c.things[address] || o.thing()
			if !s.stable {
				if had := preview[address]; had == nil || newer(s, had) > 0 {
					preview[address] = s
				}
			} else if had := c.owner[address]; had == nil || newer(s, had) > 0 {
				c.owner[address] = s
			}
		}
		if s.stable {
			c.last[s.service] = max(c.last[s.service], s.version)
			if had := lastFile[s.service+"/"+s.file]; had == nil || newer(s, had) > 0 {
				lastFile[s.service+"/"+s.file] = s
			}
		}
	}
	for address, is := range c.things {
		if !is {
			delete(c.things, address)
		}
	}

	leave := func(address string, reason string, s *spec) {
		c.left[address] = Left{Address: typename.Address(s.paths[address].path), Reason: reason, Path: s.path}
	}
	for address := range c.things {
		s := c.owner[address]
		if s == nil {
			leave(address, Preview, preview[address])
			continue
		}
		r := match(rules, s.path, address)
		if r != nil && r.Reason != Keep {
			leave(address, r.Reason, s)
			continue
		}
		if !s.paths[address].thing() {
			leave(address, Fixed, s)
			continue
		}
		if r != nil || s.version == c.last[s.service] {
			continue
		}
		// An older version is right if the newer ones only don't repeat it.
		if later := lastFile[s.service+"/"+s.file]; later != s {
			leave(address, Dropped, s)
		}
	}
	// The same thing is there twice if only the last word of the address became a
	// parameter, or the other way round: immutabilityPolicies/{} and
	// immutabilityPolicies/default.
	for address := range c.things {
		s := c.owner[address]
		if c.left[address].Reason != "" || s.version == c.last[s.service] || match(rules, s.path, address) != nil {
			continue
		}
		for other := range c.things {
			if path.Dir(other) != path.Dir(address) || other == address || c.left[other].Reason != "" {
				continue
			}
			if o := c.owner[other]; o.service == s.service && o.version > s.version && (path.Base(other) == "{}" || path.Base(address) == "{}") {
				leave(address, Renamed, s)
				break
			}
		}
	}

	used := map[*spec]bool{}
	for address, s := range c.owner {
		if c.things[address] {
			if c.left[address].Reason == "" {
				used[s] = true
			}
			continue
		}
		// What can only be read is a data source. For those the newest version of a
		// service counts, and not everything that it ever had.
		if s.paths[address].has("get") && s.version == c.last[s.service] && match(rules, s.path, address) == nil {
			used[s] = true
		}
	}
	c.used = slices.SortedFunc(maps.Keys(used), func(a, b *spec) int { return cmp.Compare(a.path, b.path) })
	return c
}

// names gives each spec a name that stays when its version changes.
type names struct {
	given map[string]string // the path without the version -> name
	taken map[string]bool
}

func newNames(before *List) *names {
	n := &names{given: map[string]string{}, taken: map[string]bool{}}
	if before != nil {
		for _, s := range before.Specs {
			// Two versions of one file can be in use. The newest keeps the name.
			n.given[s.Path], n.taken[s.Name] = s.Name, true
			if s := azureSpec(s.Path); s != nil {
				n.given[s.service+"/"+s.file] = cmp.Or(n.given[s.service+"/"+s.file], n.given[s.path])
			}
		}
	}
	return n
}

var plain = regexp.MustCompile(`[^a-z0-9]+`)

func (n *names) of(s *spec) string {
	id := s.service + "/" + s.file
	if name := cmp.Or(n.given[s.path], n.given[id]); name != "" {
		delete(n.given, s.path)
		delete(n.given, id)
		return name
	}
	word := func(s string) string { return plain.ReplaceAllString(strings.ToLower(s), "") }
	folders := strings.Split(strings.TrimPrefix(s.service, "specification/"), "/")
	area, last := word(folders[0]), word(folders[len(folders)-1])
	file := word(strings.TrimSuffix(path.Base(s.file), ".json"))
	for _, parts := range [][]string{{area, file}, {area, last, file}, {area, last, file, word(s.version)}} {
		if parts[len(parts)-1] == area {
			parts = parts[:len(parts)-1]
		}
		if name := "azure_" + strings.Join(parts, "_"); !n.taken[name] {
			n.taken[name] = true
			return name
		}
	}
	panic("two specs with the path " + s.path)
}

// documents are the files behind the references of the ones that are used.
type documents struct {
	repo *Repo
	read map[string]map[string]any
}

func (d *documents) load(specs []*spec) error {
	next := make([]string, len(specs))
	for i, s := range specs {
		next[i] = s.path
	}
	for len(next) > 0 {
		more := map[string]bool{}
		if err := d.repo.Read(next, func(p string, raw []byte) error {
			var doc map[string]any
			if err := json.Unmarshal(bom(raw), &doc); err != nil {
				return err
			}
			d.read[p] = doc
			for _, ref := range references(doc) {
				if to, _ := split(p, ref); d.read[to] == nil && !strings.Contains(to, "/examples/") {
					more[to] = true
				}
			}
			return nil
		}); err != nil {
			return err
		}
		next = next[:0]
		for _, p := range slices.Sorted(maps.Keys(more)) {
			if d.read[p] == nil {
				next = append(next, p)
			}
		}
	}
	return nil
}

func references(v any) []string {
	var out []string
	switch v := v.(type) {
	case []any:
		for _, e := range v {
			out = append(out, references(e)...)
		}
	case map[string]any:
		if ref, ok := v["$ref"].(string); ok {
			out = append(out, ref)
		}
		for name, e := range v {
			if name != "x-ms-examples" {
				out = append(out, references(e)...)
			}
		}
	}
	return out
}

// split is the file that a reference in from is to, and the place in it.
func split(from, ref string) (file, at string) {
	file, at, _ = strings.Cut(ref, "#")
	if file == "" {
		return from, at
	}
	return path.Join(path.Dir(from), file), at
}

// node is a part of a document, with the file that it is in.
type node struct {
	file string
	v    map[string]any
}

func (d *documents) follow(n node) (node, error) {
	for range 20 {
		ref, ok := n.v["$ref"].(string)
		if !ok {
			return n, nil
		}
		file, at := split(n.file, ref)
		var v any = d.read[file]
		for step := range strings.SplitSeq(strings.Trim(at, "/"), "/") {
			in, _ := v.(map[string]any)
			v = in[strings.NewReplacer("~1", "/", "~0", "~", "%20", " ").Replace(step)]
		}
		to, ok := v.(map[string]any)
		if !ok {
			return n, fmt.Errorf("%s has nothing at %s", file, ref)
		}
		n = node{file, to}
	}
	return n, fmt.Errorf("%s: a reference goes round in a circle", n.file)
}

// required are the properties without which a thing can't be created, with the
// ones inside an object that is required itself. They are in the list so that a
// change of them is seen in a diff.
func (d *documents) required(s *spec, o operations) ([]string, error) {
	item, _ := d.read[s.path]["paths"].(map[string]any)[o.path].(map[string]any)
	put, _ := item["put"].(map[string]any)
	if put == nil {
		return nil, nil
	}
	params, _ := put["parameters"].([]any)
	for _, p := range params {
		one, _ := p.(map[string]any)
		n, err := d.follow(node{s.path, one})
		if err != nil {
			return nil, err
		}
		if n.v["in"] != "body" {
			continue
		}
		schema, _ := n.v["schema"].(map[string]any)
		has := map[string]bool{}
		err = d.needs(node{n.file, schema}, "", has, 0)
		return slices.Sorted(maps.Keys(has)), err
	}
	return nil, nil
}

func (d *documents) needs(n node, prefix string, has map[string]bool, depth int) error {
	n, err := d.follow(n)
	if err != nil || depth > 8 {
		return err
	}
	props, names, err := d.properties(n, 0)
	if err != nil {
		return err
	}
	for name := range names {
		p, ok := props[name]
		if !ok {
			continue
		}
		at, err := d.follow(p)
		if err != nil {
			return err
		}
		if p.v["readOnly"] == true || at.v["readOnly"] == true {
			continue
		}
		has[prefix+name] = true
		if err := d.needs(at, prefix+name+".", has, depth+1); err != nil {
			return err
		}
	}
	return nil
}

// properties are the ones of a schema and of everything in its allOf.
func (d *documents) properties(n node, depth int) (map[string]node, map[string]bool, error) {
	props, required := map[string]node{}, map[string]bool{}
	if depth > 20 {
		return nil, nil, fmt.Errorf("%s: an allOf goes round in a circle", n.file)
	}
	parts, _ := n.v["allOf"].([]any)
	for _, p := range parts {
		one, _ := p.(map[string]any)
		in, err := d.follow(node{n.file, one})
		if err != nil {
			return nil, nil, err
		}
		more, needed, err := d.properties(in, depth+1)
		if err != nil {
			return nil, nil, err
		}
		maps.Copy(props, more)
		maps.Copy(required, needed)
	}
	own, _ := n.v["properties"].(map[string]any)
	for name, p := range own {
		if v, ok := p.(map[string]any); ok {
			props[name] = node{n.file, v}
		}
	}
	names, _ := n.v["required"].([]any)
	for _, name := range names {
		if s, ok := name.(string); ok {
			required[s] = true
		}
	}
	return props, required, nil
}
