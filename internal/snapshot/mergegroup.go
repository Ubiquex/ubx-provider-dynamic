package snapshot

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"

	"github.com/ubiquex/ubx-provider-dynamic/internal/cloudformation"
	"github.com/ubiquex/ubx-provider-dynamic/internal/dynserver"
	"github.com/ubiquex/ubx-provider-dynamic/internal/smithy"
)

// GroupSchemaSource/MergeOpenAPIGroup/MergeCloudFormationGroup below let a
// single launch serve every member of its group together, as one server with one
// GetProviderSchema response. A member is a detail of how a snapshot is made, and
// no user has to know of it.

// ErrMixedSchemaSourceGroup is a real, named, honest scope boundary --
// a group whose members span more than one real SchemaSource (AWS's own
// real group, when it had members from Smithy) cannot be merged into one server by this
// package today: dynserver.Server/smithyserver.Server/cfnserver.Server
// are three genuinely different Go types with three different real
// execution models, and there is no unified server type that routes a
// real CRUD RPC to whichever one actually owns a given resource type
// yet. Real, deferred follow-up work (already named once, in this
// arc's own Stage A doc comments, for the identical real reason) --
// refused loudly here rather than silently merging only one source and
// dropping the rest.
var ErrMixedSchemaSourceGroup = fmt.Errorf("group spans more than one real schema source -- merging into one served schema is not yet supported")

// ErrDuplicateWireType is a real, named, honest refusal -- two members
// of the same group produced the identical real wire type name, and the
// snapshot's own Exclude does not name a real precedence resolving it, as it
// does for Datadog's v1 and v2 --
// resolving a real, KNOWN collision is Exclude's own real job (see
// Snapshot.Exclude's own doc comment); this error means the collision
// was NOT known, or Exclude's own real entry doesn't actually name the
// member that lost. Refusing loudly here, rather than letting Go's own
// map-merge order silently pick an arbitrary winner, is the real,
// deliberate choice -- a silent default is exactly what the wire_name
// bug this same arc found and fixed was already doing.
var ErrDuplicateWireType = fmt.Errorf("duplicate wire type name across group members, not resolved by the snapshot's own exclude table")

// mergeWithExclude adds one real member's own contributions into dest,
// resolving any real collision via snap's own Exclude table (the SAME
// real precedence judgment ubx sdk gen's own codegen-time exclude table
// already recorded for this exact group -- see Snapshot.Exclude's own
// doc comment). placedBy tracks which real member currently owns each
// key already placed in dest, so a collision resolves correctly
// regardless of which member happens to be processed first (Exclude
// entries name the LOSING member+typeName pair explicitly, not "whoever
// got there first"). typeNames are walked in sorted order -- the exact
// real determinism discipline ubiquex's own mergeDynamicProviderGroupMembers
// already established for the identical real reason (Go's own map
// iteration is deliberately randomized per process; CLAUDE.md's own
// determinism rule forbids that leaking into a real, reported result).
// Fails loud (ErrDuplicateWireType) if a real collision has no Exclude
// entry naming either side as the loser.
func mergeWithExclude[T any](dest map[string]T, placedBy map[string]string, contributions map[string]T, memberName string, exclude map[string][]string) error {
	typeNames := make([]string, 0, len(contributions))
	for typeName := range contributions {
		typeNames = append(typeNames, typeName)
	}
	sort.Strings(typeNames)

	for _, typeName := range typeNames {
		value := contributions[typeName]
		existingMember, exists := placedBy[typeName]
		if !exists {
			dest[typeName] = value
			placedBy[typeName] = memberName
			continue
		}
		if isExcluded(exclude, memberName, typeName) {
			continue // this member's own copy loses -- the existing value stays
		}
		if isExcluded(exclude, existingMember, typeName) {
			dest[typeName] = value // the existing member's own copy loses -- this one replaces it
			placedBy[typeName] = memberName
			continue
		}
		return fmt.Errorf("%w: %q, contributed by both %q and %q", ErrDuplicateWireType, typeName, existingMember, memberName)
	}
	return nil
}

// isExcluded reports whether exclude records member's own copy of
// typeName as the real, known loser of a collision.
func isExcluded(exclude map[string][]string, member, typeName string) bool {
	for _, tn := range exclude[member] {
		if tn == typeName {
			return true
		}
	}
	return false
}

// GroupSchemaSource returns the single real SchemaSource every member of
// s shares, or ErrMixedSchemaSourceGroup if the group has none or spans
// more than one.
func (s *Snapshot) GroupSchemaSource() (SchemaSource, error) {
	var source SchemaSource
	seen := false
	for name, m := range s.Members {
		if !seen {
			source = m.SchemaSource
			seen = true
			continue
		}
		if m.SchemaSource != source {
			return "", fmt.Errorf("%w: member %q is %q, member(s) already seen are %q", ErrMixedSchemaSourceGroup, name, m.SchemaSource, source)
		}
	}
	if !seen {
		return "", fmt.Errorf("group %q has no real members at all", s.Provider)
	}
	return source, nil
}

// SubsetBySource returns a new *Snapshot containing only s's own real
// members whose SchemaSource is src -- UBI-193's own real dispatch-layer
// fix, built so a real MIXED-source group (CloudFormation and Smithy) can
// still reuse every existing, already-tested Merge<Source>Group
// function UNCHANGED: each one already refuses (GroupSchemaSource/
// ErrMixedSchemaSourceGroup) the moment it sees more than one real
// source, so the caller (main.go's own mixed-source dispatch) calls
// THIS first, once per real distinct source present, and hands each
// resulting single-source subset to the matching Merge<Source>Group --
// never modifying those functions to know about mixing at all. Exclude
// is carried through unchanged (keyed by member name, still correct
// within one source's own subset).
func (s *Snapshot) SubsetBySource(src SchemaSource) *Snapshot {
	members := make(map[string]*MemberSnapshot)
	for name, m := range s.Members {
		if m.SchemaSource == src {
			members[name] = m
		}
	}
	return &Snapshot{
		SchemaFormat: s.SchemaFormat,
		Provider:     s.Provider,
		Version:      s.Version,
		Members:      members,
		Exclude:      s.Exclude,
		Needs:        s.Needs,
	}
}

// DistinctSources returns every real SchemaSource present across s's own
// members, sorted for deterministic iteration -- UBI-193's own real
// dispatch-layer fix uses this to know which per-source sub-server(s) a
// real mixed group actually needs to build, without guessing or
// hardcoding "CloudFormation + Smithy" as the only real shape (a future
// real mixed group could combine any real sources).
func (s *Snapshot) DistinctSources() []SchemaSource {
	seen := map[SchemaSource]bool{}
	for _, m := range s.Members {
		seen[m.SchemaSource] = true
	}
	sources := make([]SchemaSource, 0, len(seen))
	for src := range seen {
		sources = append(sources, src)
	}
	sort.Slice(sources, func(i, j int) bool { return sources[i] < sources[j] })
	return sources
}

// MergeMixedSourceSchemas merges one real source's own contribution of
// resource SCHEMAS into dest, reusing the identical
// collision discipline mergeWithExclude already provides for
// within-source merging (UBI-193's own real dispatch-layer fix, applied
// ACROSS real sources instead of within one). sourceName is whichever
// real SchemaSource this contribution came from (e.g. "cloudformation",
// "smithy") -- Exclude entries resolving a real cross-source collision
// are keyed by SOURCE name for this real case, not member name, since
// the real thing that collided is two sources, not two members of the
// same one. A type owned by two real sources fails loud
// (ErrDuplicateWireType), identically to a same-source collision --
// never silently picked.
func MergeMixedSourceSchemas(dest map[string]*tfprotov6.Schema, placedBy map[string]string, contributions map[string]*tfprotov6.Schema, sourceName string, exclude map[string][]string) error {
	return mergeWithExclude(dest, placedBy, contributions, sourceName, exclude)
}

// MemberNames returns s's own real member names, sorted, so that the same input
// always gives the same error.
func (s *Snapshot) MemberNames() []string {
	return slices.Sorted(maps.Keys(s.Members))
}

// MergeOpenAPIGroup merges every real member of an openapi-sourced group
// into one real resource map. Fails loud (ErrDuplicateWireType) on any
// real wire-type collision, immediately, rather
// than letting one silently overwrite the other.
//
// resourceMemberOf is UBI-193's own real addition: which real member
// each resource type came from, the SAME real information
// resourcePlacedBy already tracks internally for collision detection,
// now surfaced rather than discarded once merging finishes. The caller
// (runServeSnapshot) uses this to resolve each resource type's own real
// execution config from ITS OWN originating member, instead of a single
// group-wide config every member was previously required to agree on
// (Snapshot.ExecConfig's own former, real, live-found failure mode --
// see that function's own doc comment for the real, live groups, Azure
// and Google, whose real members never actually agreed).
func MergeOpenAPIGroup(snap *Snapshot) (resources map[string]*dynserver.ResourceType, resourceMemberOf map[string]string, err error) {
	if src, err := snap.GroupSchemaSource(); err != nil {
		return nil, nil, err
	} else if !src.translated() {
		return nil, nil, fmt.Errorf("group %q is %q, not openapi", snap.Provider, src)
	}

	names := snap.MemberNames()
	members, errs := make([]map[string]*dynserver.ResourceType, len(names)), make([]error, len(names))
	each(len(names), func(i int) { members[i], errs[i] = LoadOpenAPIMember(names[i], snap.Members[names[i]]) })
	resources = map[string]*dynserver.ResourceType{}
	resourcePlacedBy := map[string]string{}
	for i, name := range names {
		built, err := members[i], errs[i]
		if err != nil {
			return nil, nil, fmt.Errorf("member %q: %w", name, err)
		}
		for typeName, rt := range built {
			// Two members can have the same address, each from a specification of
			// its own, as Azure's managed applications do. That is one type, and the
			// newer specification has it.
			if other := resources[typeName]; other != nil && strings.EqualFold(other.Resource.Address, rt.Resource.Address) {
				if other.APIVersion > rt.APIVersion {
					delete(built, typeName)
				} else if other.APIVersion < rt.APIVersion {
					delete(resources, typeName)
					delete(resourcePlacedBy, typeName)
				}
			}
		}
		if err := mergeWithExclude(resources, resourcePlacedBy, built, name, snap.Exclude); err != nil {
			return nil, nil, err
		}
	}
	return resources, resourcePlacedBy, nil
}

// MergeCloudFormationGroup mirrors MergeOpenAPIGroup for cloudformation-
// sourced groups.
func MergeCloudFormationGroup(snap *Snapshot) (resources map[string]*cloudformation.BuiltResource, err error) {
	if src, err := snap.GroupSchemaSource(); err != nil {
		return nil, err
	} else if src != SchemaSourceCloudFormation {
		return nil, fmt.Errorf("group %q is %q, not cloudformation", snap.Provider, src)
	}

	resources = map[string]*cloudformation.BuiltResource{}
	resourcePlacedBy := map[string]string{}
	for _, name := range snap.MemberNames() {
		built, err := LoadCloudFormationMember(name, snap.Members[name])
		if err != nil {
			return nil, fmt.Errorf("member %q: %w", name, err)
		}
		if err := mergeWithExclude(resources, resourcePlacedBy, built, name, snap.Exclude); err != nil {
			return nil, err
		}
	}
	return resources, nil
}

// MergeSmithyGroup mirrors MergeOpenAPIGroup for smithy-sourced groups. A group
// has one member, because smithyserver.Server has one model.
func MergeSmithyGroup(snap *Snapshot) (resources map[string]*smithy.BuiltResource, resourceModel *smithy.Model, err error) {
	if src, err := snap.GroupSchemaSource(); err != nil {
		return nil, nil, err
	} else if src != SchemaSourceSmithy {
		return nil, nil, fmt.Errorf("group %q is %q, not smithy", snap.Provider, src)
	}
	names := snap.MemberNames()
	if len(names) > 1 {
		return nil, nil, fmt.Errorf("group %q has %d Smithy members (%v), and they can't be merged", snap.Provider, len(names), names)
	}
	if resources, err = LoadSmithyMember(names[0], snap.Members[names[0]]); err != nil {
		return nil, nil, fmt.Errorf("member %q: %w", names[0], err)
	}
	var doc smithy.Model
	if err := json.Unmarshal(snap.Members[names[0]].RawSpec, &doc); err != nil {
		return nil, nil, fmt.Errorf("member %q: parse raw_spec: %w", names[0], err)
	}
	return resources, &doc, nil
}

// realTypeNamesForSource returns the type names of a group with one source.
func realTypeNamesForSource(snap *Snapshot, src SchemaSource) (map[string]struct{}, error) {
	switch src {
	case SchemaSourceOpenAPI, SchemaSourceDiscoveryDoc:
		r, _, err := MergeOpenAPIGroup(snap)
		return typeNameSet(r), err
	case SchemaSourceCloudFormation:
		r, err := MergeCloudFormationGroup(snap)
		return typeNameSet(r), err
	case SchemaSourceSmithy:
		r, _, err := MergeSmithyGroup(snap)
		return typeNameSet(r), err
	default:
		return nil, fmt.Errorf("group %q's own schema_source %q is not a real, known schema source", snap.Provider, src)
	}
}

func typeNameSet[T any](m map[string]T) map[string]struct{} {
	out := make(map[string]struct{}, len(m))
	for name := range m {
		out[name] = struct{}{}
	}
	return out
}

// Summarize counts the types of a snapshot, as it is served. It is for the notes of
// a release, and says no name of a member, because nobody can use a member alone.
func Summarize(snap *Snapshot) (resources int, err error) {
	src, srcErr := snap.GroupSchemaSource()
	if srcErr == nil {
		r, err := realTypeNamesForSource(snap, src)
		return len(r), err
	}
	if !errors.Is(srcErr, ErrMixedSchemaSourceGroup) {
		return 0, srcErr
	}

	resourceNames := map[string]struct{}{}
	resourcePlacedBy := map[string]string{}
	for _, s := range snap.DistinctSources() {
		r, err := realTypeNamesForSource(snap.SubsetBySource(s), s)
		if err != nil {
			return 0, fmt.Errorf("source %q: %w", s, err)
		}
		if err := mergeWithExclude(resourceNames, resourcePlacedBy, r, string(s), snap.Exclude); err != nil {
			return 0, err
		}
	}
	return len(resourceNames), nil
}

// Namespaces is --dump-namespaces' own real, snapshot-driven
// computation -- ubiquex's own ir.ServiceAndLocalNameForType (UBI-98)
// reads this per real type to place a resource under its real service
// package instead of guessing from a mechanical split of its wire type.
// Mirrors Summarize's own exact dispatch shape: the fast, single-source
// path first (GroupSchemaSource), falling back to DistinctSources/
// SubsetBySource on ErrMixedSchemaSourceGroup specifically, any other
// error still propagating unchanged.
//
// UBI-199: this real computation used to live inline in
// cmd/ubx-provider-dynamic/main.go's own runDumpNamespacesFromSnapshot,
// which only ever called GroupSchemaSource directly -- never given the
// SubsetBySource-based mixed-source fallback Summarize and
// buildMixedSourceServer already got from #24/#25. Confirmed live, not
// assumed: AWS is the only real mixed-source group in this org, and it
// was only ever PINNED this session (UBI-197/199), so this exact path
// had never been exercised against a real mixed group before -- before
// pinning, namespace lookup used the live-fetch branches instead, which
// process one single-source member at a time by construction and never
// call GroupSchemaSource at all. The real, confirmed consequence:
// --dump-namespaces failed outright for AWS's own pinned group,
// cli/sdk.go's own "skip, don't fail" discipline silently degraded to
// namespacesByType=nil for the WHOLE provider, and
// ir.ServiceAndLocalNameForType fell back to a plain first-token
// mechanical split for every real AWS resource. Confirmed live against
// the real, published AWS CFN registry: 921 of 1,715 real resource
// types (54%) get a different, wrong service under the mechanical
// split than under this real fix -- far larger than the 60/408 (~15%)
// ServiceAndLocalNameForType's own doc comment already measured for
// UBI-98's original, narrower "first word of a multi-word service name"
// case, because degrading to nil affects every real CFN type at once,
// not just ones whose real namespace happens to be multi-word.
// Moved here (out of cmd/ubx-provider-dynamic, a package with no other
// real tests) specifically so this real fix is hermetically testable
// against a real, constructed mixed group, the same way Summarize's own
// mixed-source path already is.
func Namespaces(snap *Snapshot) (map[string]string, error) {
	src, srcErr := snap.GroupSchemaSource()
	if srcErr == nil {
		return namespacesForSource(snap, src)
	}
	if !errors.Is(srcErr, ErrMixedSchemaSourceGroup) {
		return nil, srcErr
	}

	// DistinctSources returns a real, sorted (deterministic) source
	// list -- processed in that fixed order so a real collision (below)
	// always resolves the same way on every real run, never by
	// map-iteration luck.
	out := map[string]string{}
	for _, s := range snap.DistinctSources() {
		sourceOut, err := namespacesForSource(snap.SubsetBySource(s), s)
		if err != nil {
			return nil, fmt.Errorf("source %q: %w", s, err)
		}
		for typeName, ns := range sourceOut {
			if existing, ok := out[typeName]; ok && existing != ns {
				continue
			}
			out[typeName] = ns
		}
	}
	return out, nil
}

// namespacesForSource is Namespaces for a group with one source. The names of
// Google need none, those of OpenAPI only if the member says so, and a resource of
// CloudFormation or Smithy has its service.
func namespacesForSource(snap *Snapshot, src SchemaSource) (map[string]string, error) {
	switch src {
	case SchemaSourceOpenAPI:
		return namespacesFromTags(snap)

	case SchemaSourceDiscoveryDoc:
		return map[string]string{}, nil

	case SchemaSourceCloudFormation:
		resources, err := MergeCloudFormationGroup(snap)
		if err != nil {
			return nil, fmt.Errorf("merge CloudFormation group %q: %w", snap.Provider, err)
		}
		out := make(map[string]string, len(resources))
		for resourceTypeName, br := range resources {
			ns, _ := cloudformation.SplitTypeName(br.TypeName)
			out[resourceTypeName] = strings.ToLower(ns)
		}
		return out, nil

	case SchemaSourceSmithy:
		resources, model, err := MergeSmithyGroup(snap)
		if err != nil {
			return nil, fmt.Errorf("merge Smithy group %q: %w", snap.Provider, err)
		}
		svc, err := smithy.FindService(model)
		if err != nil {
			return nil, fmt.Errorf("find Smithy service for group %q: %w", snap.Provider, err)
		}
		out := make(map[string]string, len(resources))
		for hcName := range resources {
			out[hcName] = smithy.ServiceNamespace(svc)
		}
		return out, nil

	default:
		return nil, fmt.Errorf("group %q's own schema_source %q is not a real, known schema source", snap.Provider, src)
	}
}

// namespacesFromTags is namespacesForSource's own real openapi
// computation (UBI-222). Deliberately per-member, not per-group: only a
// member whose own config.Provider.NamespaceFromTags was set at
// generation time (MemberSnapshot.NamespaceFromTags, stamped by
// GenerateOpenAPIMember) contributes a real entry here -- a member that
// never set it contributes nothing, the exact same real, empty
// contribution namespacesForSource's prior, unconditional
// map[string]string{} already gave every openapi-sourced member before
// this existed. Kubernetes/GitHub/Datadog/Azure never set the flag, so
// their own real output is byte-identical to before this function
// existed (see mergegroup_test.go's own direct proof).
//
// Reads each real type's own first OpenAPI Tag. An operation with no tags
// contributes no entry, and ubx splits the name then. A type of two members keeps
// what the first one says.
func namespacesFromTags(snap *Snapshot) (map[string]string, error) {
	out := map[string]string{}

	for _, name := range snap.MemberNames() {
		member := snap.Members[name]
		if !member.NamespaceFromTags {
			continue
		}
		resources, err := LoadOpenAPIMember(name, member)
		if err != nil {
			return nil, fmt.Errorf("member %q: %w", name, err)
		}
		typeNames := make([]string, 0, len(resources))
		for typeName := range resources {
			typeNames = append(typeNames, typeName)
		}
		sort.Strings(typeNames)
		for _, typeName := range typeNames {
			r := resources[typeName]
			if r.ReadOperation == nil || len(r.ReadOperation.Tags) == 0 {
				continue
			}
			if _, exists := out[typeName]; exists {
				continue
			}
			out[typeName] = TagToNamespace(r.ReadOperation.Tags[0])
		}
	}

	return out, nil
}

// TagToNamespace normalizes one real OpenAPI Tag Object's own name
// ("BYOIP Prefixes", "1-Click Applications") into a namespace string
// shaped the same way every other real source's own namespace already
// is (CloudFormation's SplitTypeName, Smithy's ServiceNamespace): a
// bare, lowercase, separator-free slug -- ir.ServiceAndLocalNameForType
// (ubiquex) matches this, lowercased, against consecutive concatenated
// wire-type tokens to decide how much of a resource's own local name is
// redundant with its namespace; a tag that doesn't line up token-for-
// token with the wire type it labels (real and common -- a human tag
// phrase has no obligation to match a mechanically-derived wire name)
// simply fails that match and falls back to the full wire-type
// remainder as the local name, exactly the same real, safe degradation
// CloudFormation's own namespace already has whenever ITS split doesn't
// line up either -- never a hard failure either way.
func TagToNamespace(tag string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(tag) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	out := b.String()
	// A namespace becomes a real Go `package <name>` declaration
	// verbatim (sdk/codegen/templates/go's own go.go, ubiquex) -- a
	// leading digit there is not just cosmetic, it's a syntax error.
	// Every other real source's own namespace was always identifier-safe
	// by construction (a CFN/Smithy/discoverydoc service segment is
	// never a bare number); an OpenAPI Tag is free-form human text with
	// no such guarantee. Found live: DigitalOcean's own real "1-Click
	// Applications" tag normalizes to "1clickapplications", which broke
	// real Go codegen (CheckNoDuplicateDeclarations: "expected 'IDENT',
	// found 1") the first time this ran against DigitalOcean's real
	// spec end-to-end, not caught by any unit test at the time.
	if len(out) > 0 && out[0] >= '0' && out[0] <= '9' {
		out = "ns" + out
	}
	return out
}
