package snapshot

import (
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"

	"github.com/ubiquex/ubx-provider-dynamic/internal/cloudformation"
	"github.com/ubiquex/ubx-provider-dynamic/internal/dynserver"
)

// GroupSchemaSource/MergeOpenAPIGroup/MergeCloudFormationGroup below let a
// single launch serve every member of its group together, as one server with one
// GetProviderSchema response. A member is a detail of how a snapshot is made, and
// no user has to know of it.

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

// GroupSchemaSource returns the SchemaSource that all members of s have. Each has
// a server of its own, so a group of two can't be served.
func (s *Snapshot) GroupSchemaSource() (SchemaSource, error) {
	var source SchemaSource
	for i, name := range s.MemberNames() {
		of := s.Members[name].SchemaSource
		if i > 0 && of != source {
			return "", fmt.Errorf("group %q has members of %q and of %q, and a group has one source", s.Provider, source, of)
		}
		source = of
	}
	if source == "" {
		return "", fmt.Errorf("group %q has no members", s.Provider)
	}
	return source, nil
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

// Summarize counts the types of a snapshot, as it is served. It is for the notes of
// a release, and says no name of a member, because nobody can use a member alone.
func Summarize(snap *Snapshot) (resources int, err error) {
	src, err := snap.GroupSchemaSource()
	if err != nil {
		return 0, err
	}
	if src == SchemaSourceCloudFormation {
		r, err := MergeCloudFormationGroup(snap)
		return len(r), err
	}
	r, _, err := MergeOpenAPIGroup(snap)
	return len(r), err
}

// Namespaces says which service each type belongs to, for --dump-namespaces. ubx
// puts a resource in the package of its service by that, and splits the name where
// a type isn't here. The names of Google need none, those of OpenAPI only if the
// member says so, and a resource of CloudFormation has its service.
func Namespaces(snap *Snapshot) (map[string]string, error) {
	src, err := snap.GroupSchemaSource()
	if err != nil {
		return nil, err
	}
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

	default:
		return nil, fmt.Errorf("group %q's own schema_source %q is not a real, known schema source", snap.Provider, src)
	}
}

// namespacesFromTags is Namespaces' own real openapi
// computation (UBI-222). Deliberately per-member, not per-group: only a
// member whose own config.Provider.NamespaceFromTags was set at
// generation time (MemberSnapshot.NamespaceFromTags, stamped by
// GenerateOpenAPIMember) contributes a real entry here -- a member that
// never set it contributes nothing, the exact same real, empty
// contribution Namespaces' prior, unconditional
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
// is (CloudFormation's SplitTypeName): a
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
	// by construction (a CFN/discoverydoc service segment is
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
