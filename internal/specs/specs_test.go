package specs

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/ubiquex/ubx-provider-dynamic/internal/typename"
)

// repo makes a repository with the files, and reads it the way the public one is
// read.
func repo(t *testing.T, files map[string]string) *Repo {
	t.Helper()
	from := t.TempDir()
	for name, text := range files {
		at := filepath.Join(from, name)
		if err := os.MkdirAll(filepath.Dir(at), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(at, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"init", "--quiet"}, {"config", "uploadpack.allowFilter", "true"}, {"config", "uploadpack.allowAnySHA1InWant", "true"},
		{"add", "."}, {"-c", "user.name=a", "-c", "user.email=a@example.com", "-c", "commit.gpgsign=false", "commit", "--quiet", "-m", "a"}} {
		if out, err := exec.Command("git", append([]string{"-C", from}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	r, err := Open("file://"+from, t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// swagger is a spec of Azure with things: "disks/{name}" can be made, read and
// deleted, and "disks/{name} get" is only read. A word behind a ! is required.
func swagger(things ...string) string {
	paths := map[string]any{}
	for _, one := range things {
		f := strings.Fields(one)
		methods, required, props := []string{"get", "put", "delete"}, []string{}, map[string]any{}
		for _, w := range f[1:] {
			if name, ok := strings.CutPrefix(w, "!"); ok {
				required, props[name] = append(required, name), map[string]any{"type": "string"}
			} else {
				methods = strings.Split(w, ",")
			}
		}
		item := map[string]any{}
		for _, m := range methods {
			op := map[string]any{"responses": map[string]any{"200": map[string]any{"description": "ok"}}}
			if m == "put" {
				op["parameters"] = []any{map[string]any{"in": "body", "name": "body", "schema": map[string]any{"type": "object", "required": required, "properties": props}}}
			}
			item[m] = op
		}
		paths["/subscriptions/{id}/providers/"+f[0]] = item
	}
	raw, _ := json.Marshal(map[string]any{"swagger": "2.0", "paths": paths})
	return string(raw)
}

func list(t *testing.T, files map[string]string, before *List, rules string) (*List, map[string]string) {
	t.Helper()
	parsed, err := ParseRules(rules)
	if err != nil {
		t.Fatal(err)
	}
	if before == nil {
		before = &List{}
	}
	l, left, err := Azure(repo(t, files), before, parsed)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, one := range left {
		out[strings.TrimPrefix(one.Address, "/subscriptions/{}/providers/")] = one.Reason
	}
	return l, out
}

// used is what each spec is used for.
func used(l *List) map[string]string {
	out := map[string]string{}
	for _, s := range l.Specs {
		for _, t := range s.Things {
			out[strings.TrimPrefix(t.Address, "/subscriptions/{}/providers/")] = s.Path
		}
	}
	return out
}

const area = "specification/compute/resource-manager/Microsoft.Compute/"

// A new folder of Azure has only the files that changed, so the newest folder
// alone would lose the disks.
func TestAzureTakesTheNewestStableSpecOfEachThing(t *testing.T) {
	l, left := list(t, map[string]string{
		area + "stable/2024-01-01/vm.json":                          swagger("Microsoft.Compute/vms/{name}", "Microsoft.Compute/sets/{name}"),
		area + "stable/2025-01-01/vm.json":                          swagger("Microsoft.Compute/VMs/{vmName} !location", "Microsoft.Compute/locked/{name} get"),
		area + "stable/2024-06-01/disk.json":                        swagger("Microsoft.Compute/disks/{name}"),
		area + "stable/2025-01-01/sizes.json":                       swagger("Microsoft.Compute/sizes/{name} get"),
		area + "stable/2023-06-01/disk.json":                        swagger("Microsoft.Compute/disks/{name}"),
		area + "preview/2026-01-01-preview/vm.json":                 swagger("Microsoft.Compute/vms/{name}", "Microsoft.Compute/fleets/{name}"),
		area + "stable/2025-01-01/examples/a.json":                  swagger("Microsoft.Compute/never/{name}"),
		"specification/compute/data-plane/stable/2025/a.json":       swagger("Microsoft.Compute/never/{name}"),
		area + "stable/2023-01-01/vm.json":                          swagger("Microsoft.Compute/locked/{name}"),
		"specification/azsadmin/resource-manager/A/stable/1/a.json": swagger("Microsoft.Admin/things/{name}"),
	}, nil, "specification/azsadmin\tstack-admin\tnot in Azure\n")

	want := map[string]string{
		"Microsoft.Compute/VMs/{}":   area + "stable/2025-01-01/vm.json",
		"Microsoft.Compute/disks/{}": area + "stable/2024-06-01/disk.json",
	}
	if got := used(l); !same(got, want) {
		t.Errorf("used: %v, want %v", got, want)
	}
	if want := map[string]string{
		"Microsoft.Compute/sets/{}":   Dropped, // the newer file is without it
		"Microsoft.Compute/fleets/{}": Preview,
		"Microsoft.Compute/locked/{}": Fixed,
		"Microsoft.Admin/things/{}":   "stack-admin",
	}; !same(left, want) {
		t.Errorf("left out: %v, want %v", left, want)
	}
	if n := len(used(l)) + len(left); n != l.Things {
		t.Errorf("%d things are there, and %d are used or left out", l.Things, n)
	}
	for _, s := range l.Specs {
		if len(s.Things) == 0 {
			t.Errorf("%s has only things to read, and is used", s.Path)
		}
		for _, thing := range s.Things {
			if disk := strings.Contains(thing.Address, "disks"); thing.Older != disk {
				t.Errorf("%s: older is %v", thing.Address, thing.Older)
			}
		}
	}
}

func TestAzureRules(t *testing.T) {
	files := map[string]string{
		area + "stable/2024-01-01/vm.json": swagger("Microsoft.Compute/sets/{name}", "Microsoft.Compute/vms/{name}/policies/{policy}"),
		area + "stable/2024-01-01/b.json":  swagger("Microsoft.Compute/b/{name}/policies/{policy}"),
		area + "stable/2025-01-01/vm.json": swagger("Microsoft.Compute/new/{name}"),
		area + "stable/2025-01-01/c.json":  swagger("Microsoft.Compute/b/{name}/policies/default"),
	}
	_, left := list(t, files, nil, "")
	if want := map[string]string{"Microsoft.Compute/sets/{}": Dropped, "Microsoft.Compute/vms/{}/policies/{}": Dropped, "Microsoft.Compute/b/{}/policies/{}": Renamed}; !same(left, want) {
		t.Errorf("without a rule: %v, want %v", left, want)
	}
	l, left := list(t, files, nil, "Microsoft.Compute/sets\tkeep\tit works\nMicrosoft.Compute/*/*/policies\tshut-down\tin 2025\n")
	if used(l)["Microsoft.Compute/sets/{}"] != area+"stable/2024-01-01/vm.json" {
		t.Error("a rule can't keep a thing")
	}
	if left["Microsoft.Compute/vms/{}/policies/{}"] != "shut-down" {
		t.Errorf("a * in a rule isn't one word: %v", left)
	}

	for _, bad := range []string{"a\tshut-down\n", "a\tbecause\twhy\n", "a\tshut-down\t\n"} {
		if _, err := ParseRules(bad); err == nil {
			t.Errorf("%q is taken as a rule", bad)
		}
	}
}

// The same commit gives the same text, and the names of the specs stay when their
// versions change: a name is the one of a member in the snapshot.
func TestAzureSpecsKeepTheirNames(t *testing.T) {
	old := map[string]string{area + "stable/2024-01-01/vm.json": swagger("Microsoft.Compute/vms/{name}")}
	before := &List{Specs: []Spec{{Name: "azure_virtual_machine", Path: area + "stable/2023-01-01/vm.json"}}}
	l, _ := list(t, old, before, "")
	if l.Specs[0].Name != "azure_virtual_machine" {
		t.Errorf("the spec is called %s now", l.Specs[0].Name)
	}
	r := repo(t, old)
	first, left, err := Azure(r, before, nil)
	if err != nil {
		t.Fatal(err)
	}
	again, err := Parse(string(first.Text("azure", left)))
	if err != nil {
		t.Fatal(err)
	}
	second, left2, err := Azure(r, again, nil)
	if err != nil {
		t.Fatal(err)
	}
	if a, b := first.Text("azure", left), second.Text("azure", left2); string(a) != string(b) {
		t.Errorf("a second run writes another list:\n%s\n%s", a, b)
	}
	if changes := Changes(again, second, left2); len(changes) != 0 {
		t.Errorf("nothing has changed, and it says %v", changes)
	}
}

// A new version of a spec that takes a thing away, or that wants more for it, is
// said first.
func TestChanges(t *testing.T) {
	a, _ := list(t, map[string]string{
		area + "stable/2024-01-01/vm.json": swagger("Microsoft.Compute/vms/{name} !location !size", "Microsoft.Compute/sets/{name}", "Microsoft.Compute/plans/{name} get,put,patch,delete"),
	}, nil, "")
	files := map[string]string{
		area + "stable/2024-01-01/vm.json": swagger("Microsoft.Compute/vms/{name} !location !size", "Microsoft.Compute/sets/{name}", "Microsoft.Compute/plans/{name} get,put,patch,delete"),
		area + "stable/2025-01-01/vm.json": swagger("Microsoft.Compute/vms/{name} !location !zone", "Microsoft.Compute/disks/{name}", "Microsoft.Compute/plans/{name}"),
	}
	b, left, err := Azure(repo(t, files), a, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := Changes(a, b, left)
	want := []string{
		"METHOD .*plans/{} has no patch any more, in .*2025-01-01/vm.json",
		"GONE .*sets/{}: a newer version of the same file doesn't have it any more. It was in .*2024-01-01/vm.json",
		"REQUIRED .*vms/{} needs zone now, in .*2025-01-01/vm.json",
		"optional .*vms/{} doesn't need size any more",
		"new .*disks/{}",
	}
	if len(got) != len(want) {
		t.Fatalf("%d changes, want %d: %v", len(got), len(want), strings.Join(got, "\n"))
	}
	for i := range want {
		if ok, _ := regexp.MatchString("^"+strings.ReplaceAll(want[i], "{}", `\{\}`)+"$", got[i]); !ok {
			t.Errorf("%q, want %q", got[i], want[i])
		}
	}
}

// discovery is a document of Google with things that can be made, read and
// deleted.
func discovery(api, version string, things ...string) string {
	resources := map[string]any{}
	method := func(verb, name, end string, m map[string]any) map[string]any {
		m["httpMethod"], m["path"], m["id"] = verb, version+"/projects/{project}/"+name+end, api+"."+name
		return m
	}
	for _, name := range things {
		resources[name] = map[string]any{"methods": map[string]any{
			"get":    method("GET", name, "/{id}", map[string]any{"response": map[string]any{"$ref": "Thing"}}),
			"delete": method("DELETE", name, "/{id}", map[string]any{}),
			"create": method("POST", name, "", map[string]any{"request": map[string]any{"$ref": "Thing"}, "response": map[string]any{"$ref": "Thing"}, "parameters": map[string]any{"id": map[string]any{"location": "query", "type": "string"}}}),
		}}
	}
	raw, _ := json.Marshal(map[string]any{"name": api, "version": version, "rootUrl": "https://" + api + ".googleapis.com/", "servicePath": "", "resources": resources,
		"schemas": map[string]any{"Thing": map[string]any{"id": "Thing", "type": "object", "properties": map[string]any{"name": map[string]any{"type": "string"}, "size": map[string]any{"type": "string", "description": "Required. The size."}}}}})
	return string(raw)
}

func TestGoogle(t *testing.T) {
	r := repo(t, map[string]string{
		"discoveries/run.v1.json":       discovery("run", "v1", "jobs"),
		"discoveries/run.v2.json":       discovery("run", "v2", "jobs", "services"),
		"discoveries/run.v3.json":       discovery("run", "v3", "jobs", "meshes"),
		"discoveries/build.v1.json":     discovery("build", "v1", "triggers"),
		"discoveries/build.v2.json":     discovery("build", "v2", "connections"),
		"discoveries/ads.v1.json":       discovery("ads", "v1", "campaigns"),
		"discoveries/fresh.v1.json":     discovery("fresh", "v1", "things"),
		"discoveries/translate.v1.json": discovery("translate", "v1"),
		"discoveries/index.json":        "{}",
		"README.md":                     "",
	})
	before := &List{Specs: []Spec{{Name: "google_build", Path: "discoveries/build.v2.json"}, {Name: "google_gone", Path: "discoveries/gone.v1.json"}, {Name: "google_run", Path: "discoveries/run.v2.json"}, {Name: "google_translate", Path: "discoveries/translate.v1.json"}}}
	rules, err := ParseRules("ads\tads\twhy\nbuild.v1\tkeep\ttriggers are only here\n")
	if err != nil {
		t.Fatal(err)
	}
	l, left, err := Google(r, before, rules)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, s := range l.Specs {
		got = append(got, s.Name+" "+s.Path)
	}
	if want := []string{"google_build discoveries/build.v2.json", "google_build_v1 discoveries/build.v1.json", "google_gone published", "google_run discoveries/run.v2.json"}; !slices.Equal(got, want) {
		t.Errorf("used: %v, want %v", got, want)
	}
	if thing := l.Specs[1].Things; len(thing) != 1 || thing[0].Address != "//build.googleapis.com/v1/projects/{}/triggers/{}" || !slices.Equal(thing[0].Required, []string{"size"}) {
		t.Errorf("the things of build.v1: %+v", thing)
	}
	why := map[string]string{}
	for _, one := range left {
		why[one.Address] = one.Reason
	}
	if want := map[string]string{"ads.v1": "ads", "fresh.v1": New, "run.v1": OtherOne, "run.v3": OnlyThere, "translate.v1": Nothing}; !same(why, want) {
		t.Errorf("left out: %v, want %v", why, want)
	}
	if _, _, err := Google(r, before, []Rule{{"nobody", "ads", "why"}}); err == nil {
		t.Error("a rule for an API that isn't there is taken")
	}
	if _, _, err := Google(r, before, []Rule{{"translate.v1", Keep, "why"}}); err == nil {
		t.Error("a rule keeps a document with nothing to make")
	}
	again, err := Parse(string(l.Text("google", left)))
	if err != nil {
		t.Fatal(err)
	}
	if again, left2, err := Google(r, again, rules); err != nil || string(again.Text("google", left2)) != string(l.Text("google", left)) {
		t.Errorf("a second run writes another list: %v", err)
	}
}

func same(a, b map[string]string) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

// These are the files that the snapshots are made from.
func TestLists(t *testing.T) {
	for _, provider := range []string{"azure", "google"} {
		l, left, err := Load(".", provider)
		if err != nil {
			t.Fatal(err)
		}
		if !regexp.MustCompile(`^[0-9a-f]{40}$`).MatchString(l.Commit) {
			t.Errorf("%s: %q isn't a commit", provider, l.Commit)
		}
		names, seen := map[string]bool{}, map[string]string{}
		for _, s := range l.Specs {
			if names[s.Name] {
				t.Errorf("%s: two specs are %s", provider, s.Name)
			}
			names[s.Name] = true
			for _, thing := range s.Things {
				if had := seen[strings.ToLower(thing.Address)]; had != "" {
					t.Errorf("%s: %s is in %s and in %s", provider, thing.Address, had, s.Path)
				}
				seen[strings.ToLower(thing.Address)] = s.Path
			}
		}
		for _, one := range left {
			if Reasons[one.Reason] == "" {
				t.Errorf("%s: %s is left out because of %q, which isn't a reason", provider, one.Address, one.Reason)
			}
			if one.Reason == New {
				t.Errorf("%s: nobody has said whether %s is infrastructure. It needs a line in %s-rules.txt", provider, one.Address, provider)
			}
		}

		// Whatever the list has is a type, or is counted with the reason why it is none.
		text, err := os.ReadFile("../circle/testdata/" + provider + "-paths.txt")
		if err != nil {
			t.Fatal(err)
		}
		counted := map[string]bool{}
		for line := range strings.Lines(string(text)) {
			path, _, _ := strings.Cut(line, "\t")
			counted[strings.ToLower(typename.Address(path))] = true
		}
		for _, one := range typename.FixedNames(provider).Lines {
			counted[strings.ToLower(one.Address)] = true
		}
		for _, s := range l.Specs {
			for _, thing := range s.Things {
				at := strings.ToLower(thing.Address)
				if rest, ok := strings.CutPrefix(at, "//"); ok && !counted[at] {
					at = rest[strings.Index(rest, "/"):] // the other file has the paths without the host
				}
				if !counted[at] {
					t.Errorf("%s: %s is in the list, and it is neither a type nor counted as none", provider, thing.Address)
				}
			}
		}
	}
}

// Who may do what on a thing is something to manage, also if nobody makes the thing.
func TestADocumentWithAPolicyAlone(t *testing.T) {
	r := repo(t, map[string]string{"discoveries/billing.v1.json": `{"name": "billing", "version": "v1", "rootUrl": "https://billing.googleapis.com/", "servicePath": "",
	 "schemas": {"Policy": {"type": "object", "properties": {"bindings": {"type": "array", "items": {"type": "object", "properties": {}}}}}, "Set": {"type": "object", "properties": {"policy": {"$ref": "Policy"}}}},
	 "resources": {"accounts": {"methods": {
	  "getIamPolicy": {"httpMethod": "GET", "path": "v1/accounts/{id}:getIamPolicy", "response": {"$ref": "Policy"}},
	  "setIamPolicy": {"httpMethod": "POST", "path": "v1/accounts/{id}:setIamPolicy", "request": {"$ref": "Set"}, "response": {"$ref": "Policy"}}}}}}`})
	_, left, err := Google(r, &List{}, nil)
	if err != nil || len(left) != 1 || left[0].Reason != New {
		t.Errorf("nobody is asked about it: %+v, %v", left, err)
	}
	l, _, err := Google(r, &List{}, []Rule{{"billing.v1", Keep, "why"}})
	if err != nil || len(l.Specs) != 1 || len(l.Specs[0].Things) != 1 || l.Specs[0].Things[0].Address != "//billing.googleapis.com/v1/accounts/{}:getIamPolicy" {
		t.Errorf("used: %+v, %v", l, err)
	}
}
