package sensitive

import (
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/ubiquex/ubx-provider-dynamic/internal/names"
)

func text(name string) *tfprotov6.SchemaAttribute {
	return &tfprotov6.SchemaAttribute{Name: name, Type: tftypes.String, Optional: true}
}

func of(name string, typ tftypes.Type) *tfprotov6.SchemaAttribute {
	return &tfprotov6.SchemaAttribute{Name: name, Type: typ, Optional: true}
}

func object(name string, in ...*tfprotov6.SchemaAttribute) *tfprotov6.SchemaAttribute {
	return &tfprotov6.SchemaAttribute{Name: name, Optional: true, NestedType: &tfprotov6.SchemaObject{Nesting: tfprotov6.SchemaObjectNestingModeList, Attributes: in}}
}

// marked are the paths of the secrets.
func marked(attrs []*tfprotov6.SchemaAttribute, at string) (out []string) {
	for _, a := range attrs {
		if a.Sensitive {
			out = append(out, at+a.Name)
		}
		if a.NestedType != nil {
			out = append(out, marked(a.NestedType.Attributes, at+a.Name+".")...)
		}
	}
	return out
}

func line(secret bool, typeName, path string) Line {
	return Line{Secret: secret, Type: typeName, Path: path}
}

// with puts other lists in the place of ours.
func with(t *testing.T, lines ...Line) {
	t.Helper()
	was := all
	byName.Clear()
	t.Cleanup(func() { all = was; byName.Clear() })
	all = func() map[string][]Line { return map[string][]Line{"acme": lines} }
}

func TestMark(t *testing.T) {
	// A line for one type comes before one for every type, and then the first counts.
	with(t, line(false, "acme_door", "**.token"), line(true, "acme_door", "safe"), line(true, "acme_w*", "code"), line(true, "*", "**.code_?"), line(false, "*", "**.code_x"), line(true, "*", "user"))
	same := object("in", text("password"), text("name"))
	attrs := []*tfprotov6.SchemaAttribute{
		text("name"), text("password"), text("code"), text("code_x"),
		object("list", text("token"), object("deep", text("code_1"), text("new_secret"))),
		object("user", text("name"), text("private_key")),
		object("safe", text("name"), of("size", tftypes.Number), object("more", text("label"))),
		of("password_set", tftypes.Bool), of("max_tokens", tftypes.Number),
		same, {Name: "again", Optional: true, NestedType: same.NestedType},
	}
	door := []string{"password", "code_x", "list.deep.code_1", "list.deep.new_secret", "user.private_key", "safe.name", "safe.more.label", "in.password", "again.password"}
	window := []string{"password", "code", "code_x", "list.token", "list.deep.code_1", "list.deep.new_secret", "user.private_key", "in.password", "again.password"}
	for typeName, want := range map[string][2][]string{
		"acme_door":   {door, {"password", "list.deep.new_secret", "user.private_key", "in.password", "again.password"}},
		"acme_window": {window, {"password", "list.token", "list.deep.new_secret", "user.private_key", "in.password", "again.password"}},
	} {
		got, undecided := Mark(typeName, attrs)
		if is := marked(got, ""); !slices.Equal(is, want[0]) {
			t.Errorf("%s: the secrets are\n%q, want\n%q", typeName, is, want[0])
		}
		if !slices.Equal(undecided, want[1]) {
			t.Errorf("%s: undecided are\n%q, want\n%q", typeName, undecided, want[1])
		}
	}
	if is := marked(attrs, ""); len(is) > 0 {
		t.Errorf("the attributes that came in are changed: %q", is)
	}
}

// What the spec marks is a secret without a line, and a line that says none doesn't
// take it away, unless it has a reason. Of an object everything in it is one, except what is no text or is one
// of a few words.
func TestMarkOfTheSpec(t *testing.T) {
	with(t, line(false, "*", "**.code"), line(false, "*", "open.token"))
	tree := names.Tree{
		"code":  {Real: "code", Secret: true},
		"login": {Real: "login", Secret: true, Children: names.Tree{"user": {Real: "user"}, "kind": {Real: "kind", Listed: true}, "on": {Real: "on"}}},
		"kind":  {Real: "kind", Secret: true, Listed: true},
		"open":  {Real: "open", Open: []names.Inside{{Path: "token"}}},
		"wide":  {Real: "wide", Open: []names.Inside{{Path: "name"}, {Path: "in.word", Secret: true}}},
		"broad": {Real: "broad", Open: []names.Inside{{Path: "in.password"}}},
	}
	got, undecided := Mark("acme_door", []*tfprotov6.SchemaAttribute{text("code"), object("login", text("user"), text("kind"), of("on", tftypes.Bool)), text("kind"),
		of("open", tftypes.DynamicPseudoType), of("wide", tftypes.DynamicPseudoType), of("broad", tftypes.DynamicPseudoType)}, tree)
	if is, want := marked(got, ""), []string{"code", "login.user", "wide", "broad"}; !slices.Equal(is, want) {
		t.Errorf("the secrets are %q, want %q", is, want)
	}
	if want := []string{"broad.in.password"}; !slices.Equal(undecided, want) {
		t.Errorf("undecided are %q, want %q", undecided, want)
	}
}

// A mark can be wrong. The line that says so is for one type and one path, and it has the
// reason in it. What is beside it in a marked object stays a secret.
func TestAMarkOfTheSpecThatIsWrong(t *testing.T) {
	no := func(path string) Line { return Line{Type: "acme_door", Path: path, Why: "it is an ID"} }
	with(t, no("workspace_id"), no("login.client_id"), line(false, "acme_door", "login.key"))
	tree := names.Tree{"workspace_id": {Real: "workspaceId", Secret: true}, "login": {Real: "login", Secret: true, Children: names.Tree{"client_id": {Real: "clientId"}, "key": {Real: "key"}}}}
	attrs := []*tfprotov6.SchemaAttribute{text("workspace_id"), object("login", text("client_id"), text("key"))}
	for typeName, want := range map[string][]string{"acme_door": {"login.key"}, "acme_window": {"workspace_id", "login.client_id", "login.key"}} {
		if got, _ := Mark(typeName, attrs, tree); !slices.Equal(marked(got, ""), want) {
			t.Errorf("%s: the secrets are %q, want %q", typeName, marked(got, ""), want)
		}
	}
	for text, ok := range map[string]bool{
		"none acme_door a.b # it is an ID": true,
		"none acme_door a.b":               true,
		"none * **.b":                      true,
		"none acme_door a.b # ":            false,
		"none * a.b # it is an ID":         false,
		"none acme_door **.b # it is":      false,
		"none acme_d* a.b # it is":         false,
		"secret acme_door a.b # it is":     false,
		"none acme_door a.b it is an ID":   false,
	} {
		if l, err := read(text); (err == nil) != ok || ok && (l.Why != "") != strings.Contains(text, "#") {
			t.Errorf("%q is %+v, %v", text, l, err)
		}
	}
}

func TestUndecided(t *testing.T) {
	if err := Undecided(map[string][]string{"acme_door": nil}); err != nil {
		t.Error(err)
	}
	err := Undecided(map[string][]string{"acme_door": {"b.token", "a.token"}})
	if err == nil || !strings.HasSuffix(err.Error(), "\n  acme_door\ta.token\n  acme_door\tb.token") {
		t.Errorf("the error is %v", err)
	}
}

// Every list can be read, and no line is there twice.
func TestLists(t *testing.T) {
	for _, provider := range strings.Fields("all aws azure cloudflare datadog digitalocean github google kubernetes") {
		had := map[[2]string]bool{}
		for _, l := range List(provider) {
			if had[[2]string{l.Type, l.Path}] {
				t.Errorf("%s: %s %s is there twice", provider, l.Type, l.Path)
			}
			had[[2]string{l.Type, l.Path}] = true
		}
		if len(had) == 0 {
			t.Errorf("there is no list for %s", provider)
		}
	}
}
