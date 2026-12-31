package dynserver

import (
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/ubiquex/ubx-provider-dynamic/internal/settings"
)

// says gives the server settings, as ubx does.
func (x *api) says(all map[string]string) {
	x.t.Helper()
	typ := settings.Schema(x.s.ProviderName).ValueType().(tftypes.Object)
	v := map[string]tftypes.Value{}
	for name, is := range typ.AttributeTypes {
		if v[name] = tftypes.NewValue(is, nil); all[name] != "" {
			v[name] = tftypes.NewValue(is, all[name])
		}
	}
	dv, err := tfprotov6.NewDynamicValue(typ, tftypes.NewValue(typ, v))
	if err != nil {
		x.t.Fatal(err)
	}
	chosen := settings.New(x.s.ProviderName)
	if resp, err := chosen.Configure(x.s.ProviderName, &tfprotov6.ConfigureProviderRequest{Config: &dv}); err != nil || len(resp.Diagnostics) > 0 {
		x.t.Fatal(resp, err)
	}
	x.s.Settings, x.rt.Settings = chosen, chosen
}

const cluster = "https://kubernetes.example.invalid"

// The namespace of a thing is the one of the stack if nobody says another one,
// and it stays the one that the thing was made in.
func TestANamespaceThatNobodySays(t *testing.T) {
	config := thing(`"metadata": ` + metadata + `, ` + hasSize)
	x := newAPIOf(t, "kubernetes", crud("/api/v1/namespaces/{namespace}/configs", "name", "patch", config, config))
	a := attribute(x.rt.Schema.Block.Attributes, "metadata", "namespace")
	if a.Required || !a.Optional || !a.Computed || !strings.Contains(a.Description, "the setting namespace") {
		t.Errorf("the schema has metadata.namespace as %+v", a)
	}
	if a := attribute(x.rt.Schema.Block.Attributes, "metadata", "name"); !a.Required {
		t.Error("a name can be left out")
	}
	in := func(namespace string) string { return "/api/v1/namespaces/" + namespace + "/configs" }

	x.says(map[string]string{"server": cluster})
	if _, no := x.apply(nil, object{"metadata": object{"name": "a"}}); !x.marked || !strings.Contains(no, "metadata.namespace isn't set") || !strings.Contains(no, "the setting namespace") {
		t.Errorf("without a namespace anywhere, a create says %q", no)
	}
	x.was()

	x.says(map[string]string{"server": cluster, "namespace": "one"})
	x.answers(200, `{"metadata": {"name": "a"}, "size": 1}`)
	state := x.must(nil, object{"metadata": object{"name": "a"}, "size": 1})
	x.was(request{"POST", in("one"), `{"metadata": {"name": "a", "namespace": "one"}, "size": 1}`})
	equal(t, "the state", state, object{"metadata": object{"name": "a", "namespace": "one"}, "size": 1})
	x.answers(200, `{"metadata": {"name": "a"}, "size": 1}`).must(nil, object{"metadata": object{"name": "a", "namespace": "two"}, "size": 1})
	x.was(request{"POST", in("two"), `{"metadata": {"name": "a", "namespace": "two"}, "size": 1}`})

	// Another namespace for what comes next. What is there stays where it is.
	x.says(map[string]string{"server": cluster, "namespace": "three"})
	equal(t, "a read", x.answers(200, `{"metadata": {"name": "a"}, "size": 1}`).read(state), state)
	x.was(request{"GET", in("one") + "/a", ""})
	next := object{"metadata": object{"name": "a"}, "size": 2}
	if got := x.replaces(state, next); got != "" {
		t.Errorf("a change that says no namespace makes it again, because of %s", got)
	}
	x.answers(200, `{"metadata": {"name": "a"}, "size": 2}`)
	equal(t, "the state after a change", x.must(state, next), object{"metadata": object{"name": "a", "namespace": "one"}, "size": 2})
	x.was(request{"PATCH", in("one") + "/a", `{"size": 2}`})
	x.answers(200, `{}`)
	moved := object{"metadata": object{"name": "a", "namespace": "three"}, "size": 1}
	if got := x.replaces(state, moved); !strings.Contains(got, "namespace") {
		t.Errorf("another namespace is no reason to make it again: %q", got)
	}
	if _, no := x.apply(state, moved); !x.marked || !strings.Contains(no, "only in the create") {
		t.Errorf("another namespace says %q", no)
	}
	x.was()
	x.answers(200, `{}`).must(state, nil)
	x.was(request{"DELETE", in("one") + "/a", ""})

	// What ubx looks for without knowing where is in the namespace of the stack.
	x.answers(200, `{"metadata": {"name": "b"}, "size": 1}`)
	equal(t, "a read of what isn't known", x.read(object{"metadata": object{"name": "b"}}), object{"metadata": object{"name": "b", "namespace": "three"}, "size": 1})
	x.was(request{"GET", in("three") + "/b", ""})
}

// An import says where the thing is, and the state has it from there.
func TestAnImportSaysWhere(t *testing.T) {
	disk := thing(`"name": {"type": "string"}, ` + hasSize)
	x := newAPIOf(t, "azure", crud("/subscriptions/{subscriptionId}/disks", "name", "patch", disk, disk))
	x.says(map[string]string{"subscription_id": "11111111-1111-1111-1111-111111111111"})
	x.answers(200, `{"name": "a", "size": 1}`)
	resp, err := x.s.ImportResourceState(t.Context(), &tfprotov6.ImportResourceStateRequest{TypeName: x.rt.TypeName, ID: "other/a"})
	if err != nil || len(resp.Diagnostics) > 0 {
		t.Fatal(resp, err)
	}
	if got := x.state(resp.ImportedResources[0].State); got["subscriptionId"] != "other" {
		t.Errorf("the state is %v", got)
	}
}
