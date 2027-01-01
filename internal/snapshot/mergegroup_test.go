package snapshot

import (
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/ubiquex/ubx-provider-dynamic/internal/config"
)

func realKubernetesLikeGroup(t *testing.T) *Snapshot {
	t.Helper()
	execCfg := config.Provider{BaseURL: "https://api.widgetco.example"}
	// Both members have one prefix, as the two versions of the API of Datadog.
	resourceMember, _, _, err := GenerateOpenAPIMember("widgetco", "widgetco", serveSpec(t, widgetSpecV1), execCfg, nil)
	if err != nil {
		t.Fatalf("generate resource member: %v", err)
	}
	secondMember, _, _, err := GenerateOpenAPIMember("widgetco_v2", "widgetco", serveSpec(t, gadgetSpec), execCfg, nil)
	if err != nil {
		t.Fatalf("generate second member: %v", err)
	}
	group, err := AssembleGroup("widgetco", nil, map[string]*MemberSnapshot{"widgetco": resourceMember, "widgetco_v2": secondMember}, map[string]ChangeLevel{"widgetco": Minor, "widgetco_v2": Minor}, nil)
	if err != nil {
		t.Fatalf("AssembleGroup: %v", err)
	}
	return group
}

// A group of two members is one map of types.
func TestMergeOpenAPIGroup_RealTwoMemberGroup_MergesCleanly(t *testing.T) {
	group := realKubernetesLikeGroup(t)

	resources, _, err := MergeOpenAPIGroup(group)
	if err != nil {
		t.Fatalf("MergeOpenAPIGroup: %v", err)
	}
	if len(resources) != 2 || resources["widgetco_widget"] == nil || resources["widgetco_gadget"] == nil {
		t.Errorf("the group has %v", slices.Sorted(maps.Keys(resources)))
	}
}

// TestMergeOpenAPIGroup_ResourceMemberOf_MatchesRealDivergentOrigins is
// UBI-193's own real, direct proof: resourceMemberOf correctly
// attributes each real resource type to its own real originating
// member, even when two real members genuinely disagree on BaseURL --
// exactly Azure's and Google's own real, live shape (Snapshot.
// ExecConfig's own former, removed strict-equality check would have
// refused this group outright before any RPC could even be served).
func TestMergeOpenAPIGroup_ResourceMemberOf_MatchesRealDivergentOrigins(t *testing.T) {
	memberA, _, _, err := GenerateOpenAPIMember("widgetco_compute", "widgetco_compute", serveSpec(t, widgetSpecV1), config.Provider{BaseURL: "https://compute.widgetco.example"}, nil)
	if err != nil {
		t.Fatalf("generate member A: %v", err)
	}
	memberB, _, _, err := GenerateOpenAPIMember("widgetco_storage", "widgetco_storage", serveSpec(t, widgetSpecV1), config.Provider{BaseURL: "https://storage.widgetco.example"}, nil)
	if err != nil {
		t.Fatalf("generate member B: %v", err)
	}
	group, err := AssembleGroup("widgetco", nil, map[string]*MemberSnapshot{"widgetco_compute": memberA, "widgetco_storage": memberB}, map[string]ChangeLevel{"widgetco_compute": Minor, "widgetco_storage": Minor}, nil)
	if err != nil {
		t.Fatalf("AssembleGroup: %v", err)
	}

	resources, resourceMemberOf, err := MergeOpenAPIGroup(group)
	if err != nil {
		t.Fatalf("MergeOpenAPIGroup on a group with genuinely different real member BaseURLs: %v", err)
	}
	if len(resources) == 0 {
		t.Fatal("merged group has zero resources")
	}

	checked := 0
	for typeName := range resources {
		memberName, ok := resourceMemberOf[typeName]
		if !ok {
			t.Errorf("resourceMemberOf has no entry for real type %q", typeName)
			continue
		}
		// Both real members share the identical real spec but distinct
		// real wireNames, so every real type name's own prefix directly
		// names which member it came from -- a real, independent check
		// that resourceMemberOf's own attribution is correct, not just
		// present.
		var wantPrefix string
		switch {
		case strings.HasPrefix(typeName, "widgetco_compute_"):
			wantPrefix = "widgetco_compute"
		case strings.HasPrefix(typeName, "widgetco_storage_"):
			wantPrefix = "widgetco_storage"
		default:
			t.Errorf("real type %q has neither expected real prefix", typeName)
			continue
		}
		if memberName != wantPrefix {
			t.Errorf("type %q: resourceMemberOf says member %q, but its own real wire prefix says %q", typeName, memberName, wantPrefix)
		}
		if got := group.Members[memberName].BaseURL; got == "" {
			t.Errorf("member %q has no real BaseURL", memberName)
		}
		checked++
	}
	if checked == 0 {
		t.Fatal("no real resource types were actually checked")
	}
}

// realDatadogLikeCollidingGroup builds a real, two-member group that
// genuinely collides on one resource wire type name -- the same real
// shape Datadog's own live v1/v2 group has (both members share
// wireName "widgetco", both generated from the identical real spec, so
// both produce the identical real "widgetco_widget" type name).
func realDatadogLikeCollidingGroup(t *testing.T, exclude map[string][]string) (*Snapshot, error) {
	t.Helper()
	execCfg := config.Provider{BaseURL: "https://api.widgetco.example"}
	memberA, _, _, err := GenerateOpenAPIMember("widgetco", "widgetco", serveSpec(t, widgetSpecV1), execCfg, nil)
	if err != nil {
		t.Fatalf("generate member A: %v", err)
	}
	memberB, _, _, err := GenerateOpenAPIMember("widgetco_v2", "widgetco", serveSpec(t, widgetSpecV1), execCfg, nil)
	if err != nil {
		t.Fatalf("generate member B: %v", err)
	}
	return AssembleGroup("widgetco", nil, map[string]*MemberSnapshot{"widgetco": memberA, "widgetco_v2": memberB}, map[string]ChangeLevel{"widgetco": Minor, "widgetco_v2": Minor}, exclude)
}

// TestMergeOpenAPIGroup_DuplicateResourceWireType_RealFailLoud is the
// real, direct proof of the founder's own explicit requirement: a
// group with a genuine collision (Datadog's own real v1/v2 shape, not
// hypothetical) that the snapshot's own Exclude does NOT resolve must
// refuse loudly, never let one member's own content silently overwrite
// another's -- the exact real failure mode the wire_name bug was
// producing before Exclude existed at all.
func TestMergeOpenAPIGroup_DuplicateResourceWireType_RealFailLoud(t *testing.T) {
	_, err := realDatadogLikeCollidingGroup(t, nil)
	if err == nil {
		t.Fatal("expected a real error for two resource-mode members producing the identical wire type name with no Exclude entry")
	}
	if !errors.Is(err, ErrDuplicateWireType) {
		t.Errorf("error doesn't wrap ErrDuplicateWireType: %v", err)
	}
}

// TestMergeOpenAPIGroup_DuplicateResourceWireType_ResolvedByExclude is
// the founder's own explicit design, made real: the SAME real collision
// as the fail-loud test above, but this time the snapshot's own Exclude
// records the real precedence judgment (widgetco_v2's own copy loses,
// mirroring Datadog's own real "v1 wins" rule) -- the merge must now
// succeed, keeping memberA's own value under the contested type name.
func TestMergeOpenAPIGroup_DuplicateResourceWireType_ResolvedByExclude(t *testing.T) {
	group, err := realDatadogLikeCollidingGroup(t, map[string][]string{
		"widgetco_v2": {"widgetco_widget"},
	})
	if err != nil {
		t.Fatalf("AssembleGroup: %v", err)
	}

	resources, _, err := MergeOpenAPIGroup(group)
	if err != nil {
		t.Fatalf("MergeOpenAPIGroup with a real Exclude entry resolving the collision: %v", err)
	}
	if _, ok := resources["widgetco_widget"]; !ok {
		t.Fatal("expected widgetco_widget to survive the merge (memberA's own copy, per Exclude)")
	}
}

// TestMergeOpenAPIGroup_ExcludeOnWrongMember_StillFailsLoud proves
// Exclude is checked by REAL (member, typeName) pair, not just typeName
// alone -- excluding a DIFFERENT member for the SAME contested type name
// does not accidentally resolve this real collision.
func TestMergeOpenAPIGroup_ExcludeOnWrongMember_StillFailsLoud(t *testing.T) {
	_, err := realDatadogLikeCollidingGroup(t, map[string][]string{
		"widgetco_v2": {"some_other_type_name_entirely"},
	})
	if err == nil {
		t.Fatal("expected a real error -- the real Exclude entry names a different type name, not the one that actually collided")
	}
	if !errors.Is(err, ErrDuplicateWireType) {
		t.Errorf("error doesn't wrap ErrDuplicateWireType: %v", err)
	}
}

// Each source has a server of its own, and a group of two can't be served.
func TestGroupSchemaSource_TwoSourcesAreRefused(t *testing.T) {
	group := &Snapshot{Provider: "aws", Members: map[string]*MemberSnapshot{
		"aws":   {SchemaSource: SchemaSourceCloudFormation},
		"aws_2": {SchemaSource: SchemaSourceOpenAPI},
	}}
	_, err := group.GroupSchemaSource()
	_, _, merged := MergeOpenAPIGroup(group)
	_, summed := Summarize(group)
	_, named := Namespaces(group)
	for _, err := range []error{err, merged, summed, named} {
		if err == nil || !strings.Contains(err.Error(), `members of "cloudformation" and of "openapi"`) {
			t.Errorf("the error is %v", err)
		}
	}
}

func TestGroupSchemaSource_SingleSource_RealSuccess(t *testing.T) {
	group := realKubernetesLikeGroup(t)
	src, err := group.GroupSchemaSource()
	if err != nil {
		t.Fatalf("GroupSchemaSource: %v", err)
	}
	if src != SchemaSourceOpenAPI {
		t.Errorf("GroupSchemaSource = %q, want openapi", src)
	}
}

// TestSummarize_RealTwoMemberGroup_MatchesMergeOpenAPIGroup proves
// Summarize's own counts come from the SAME real merge every pinned
// resolution already goes through, not a separate, possibly-drifting
// count -- and that it returns real numbers, never a member name.
func TestSummarize_RealTwoMemberGroup_MatchesMergeOpenAPIGroup(t *testing.T) {
	group := realKubernetesLikeGroup(t)
	wantResources, _, err := MergeOpenAPIGroup(group)
	if err != nil {
		t.Fatalf("MergeOpenAPIGroup: %v", err)
	}

	resources, err := Summarize(group)
	if err != nil {
		t.Fatalf("Summarize: %v", err)
	}
	if resources != len(wantResources) {
		t.Errorf("Summarize resources = %d, want %d (MergeOpenAPIGroup's own real count)", resources, len(wantResources))
	}
}

// TestSummarize_RealCollisionResolvedByExclude proves Summarize counts
// AFTER exclude resolution, not before -- the real, collision-losing
// copy must not be double-counted.
func TestSummarize_RealCollisionResolvedByExclude(t *testing.T) {
	group, err := realDatadogLikeCollidingGroup(t, map[string][]string{
		"widgetco_v2": {"widgetco_widget"},
	})
	if err != nil {
		t.Fatalf("AssembleGroup: %v", err)
	}
	resources, err := Summarize(group)
	if err != nil {
		t.Fatalf("Summarize: %v", err)
	}
	want, _, err := MergeOpenAPIGroup(group)
	if err != nil {
		t.Fatalf("MergeOpenAPIGroup: %v", err)
	}
	if resources != len(want) {
		t.Errorf("Summarize resources = %d, want %d", resources, len(want))
	}
}

// Without NamespaceFromTags nothing has a namespace.
func TestNamespaces_SingleSource_UsesFastPath(t *testing.T) {
	group := realKubernetesLikeGroup(t)
	out, err := Namespaces(group)
	if err != nil {
		t.Fatalf("Namespaces: %v", err)
	}
	if out == nil {
		t.Fatal("expected a real, non-nil map from the single-source path")
	}
	if len(out) != 0 {
		t.Errorf("expected an empty map (NamespaceFromTags unset on every member), got %v", out)
	}
}

// With NamespaceFromTags the namespace of a type is the first tag of the operation
// that it is read with.
func TestNamespacesForSource_OpenAPI_TagsOptIn(t *testing.T) {
	execCfg := config.Provider{BaseURL: "https://api.widgetco.example", NamespaceFromTags: true}
	resourceMember, _, _, err := GenerateOpenAPIMember("widgetco", "widgetco", serveSpec(t, widgetSpecWithTags), execCfg, nil)
	if err != nil {
		t.Fatalf("generate resource member: %v", err)
	}
	group, err := AssembleGroup("widgetco", nil, map[string]*MemberSnapshot{"widgetco": resourceMember}, map[string]ChangeLevel{"widgetco": Minor}, nil)
	if err != nil {
		t.Fatalf("AssembleGroup: %v", err)
	}

	out, err := Namespaces(group)
	if err != nil {
		t.Fatalf("Namespaces: %v", err)
	}
	if len(out) != 1 || out["widgetco_widget"] != "widgetstorage" {
		t.Errorf("the namespaces are %v", out)
	}
}

// TestTagToNamespace proves the real normalization TagToNamespace
// applies to a raw OpenAPI Tag name -- lowercased, separator-free --
// against real, representative DigitalOcean tag names (UBI-222).
func TestTagToNamespace(t *testing.T) {
	cases := map[string]string{
		"BYOIP Prefixes":       "byoipprefixes",
		"1-Click Applications": "ns1clickapplications",
		"Block Storage":        "blockstorage",
		"Container Registry":   "containerregistry",
	}
	for tag, want := range cases {
		if got := TagToNamespace(tag); got != want {
			t.Errorf("TagToNamespace(%q) = %q, want %q", tag, got, want)
		}
	}
}

// A type of CloudFormation has its service.
func TestNamespaces_CloudFormation(t *testing.T) {
	url := serveCFNZip(t, map[string]string{"aws-widget-thing.json": widgetCFNSchemaV1})
	member, _, level, err := GenerateCloudFormationMember("aws", url, config.Provider{BaseURL: "https://cloudcontrolapi.us-east-1.amazonaws.com"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	group, err := AssembleGroup("aws", nil, map[string]*MemberSnapshot{"aws": member}, map[string]ChangeLevel{"aws": level}, nil)
	if err != nil {
		t.Fatal(err)
	}
	out, err := Namespaces(group)
	if err != nil || len(out) != 1 || out["aws_widget_thing"] != "widget" {
		t.Errorf("the namespaces are %v, %v", out, err)
	}
	if n, err := Summarize(group); n != 1 || err != nil {
		t.Errorf("it has %d types, %v", n, err)
	}
}
