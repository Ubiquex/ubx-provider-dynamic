package snapshot

import (
	"cmp"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"

	"github.com/ubiquex/ubx-provider-dynamic/internal/auth"
	"github.com/ubiquex/ubx-provider-dynamic/internal/cloudformation"
	"github.com/ubiquex/ubx-provider-dynamic/internal/config"
	"github.com/ubiquex/ubx-provider-dynamic/internal/discoverydoc"
	"github.com/ubiquex/ubx-provider-dynamic/internal/dynserver"
	"github.com/ubiquex/ubx-provider-dynamic/internal/openapi"
	"github.com/ubiquex/ubx-provider-dynamic/internal/resourcemap"
	"github.com/ubiquex/ubx-provider-dynamic/internal/settings"
	"github.com/ubiquex/ubx-provider-dynamic/internal/smithy"
	"github.com/ubiquex/ubx-provider-dynamic/internal/typename"
)

// AssembleGroup combines already-generated member snapshots into one
// real, versioned group container. The group's own Version is derived
// mechanically: the MAX real ChangeLevel found across every member
// (memberLevels, one entry per member in members -- ModeResource members
// diff against their own prior translated schema, ModeDataSource members
// the same, both using the identical real DiffLevel one level down), plus
// Major, unconditionally, for any member prev.Members had that members
// does not -- a whole member disappearing is always a real, breaking
// change to the group's own published surface, regardless of what that
// member's own content used to look like. prev == nil means the group's
// own first-ever snapshot (every member is new content, Minor at most,
// matching NextVersion("", ...)'s own real, existing single-member
// discipline one level up -- never hand-picked here either).
//
// exclude is UBI-182's own real precedence record -- which real member's
// own copy of a colliding wire type name loses, keyed by member name.
// Recorded on the returned Snapshot verbatim (never inferred, never
// computed here): this is the SAME real judgment ubiquex's own
// [dynamic_provider_groups.<x>.exclude] table already made for codegen
// (e.g. Datadog's own real v1/v2 collisions -- v1's richer version
// wins), passed through by whatever real caller already has it (the
// group's own hash-watch.yml, via --group-exclude), not invented fresh
// here. May be nil for a group with no known real collisions.
// AssembleOption configures AssembleGroup. Variadic rather than a wider
// signature so the eighteen existing call sites stay as they are, and so
// the default behaviour is the one you get by not asking for anything.
type AssembleOption func(*assembleConfig)

type assembleConfig struct{ forceOnBinaryChange bool }

// ForceBinaryVersionBump makes a CHANGE of GeneratedByBinaryVersion force
// at least a Patch bump, even when no member's own content moved.
//
// Off by default, deliberately, and that default is UBI-249's: the bump
// used to fire on every value change, which meant a single unrelated
// ubx-provider-dynamic tag made all eight providers manufacture a schema
// release whose entire diff was a version string, and each of those
// silently staled every ubiquex pin.
//
// But a release CAN change what a snapshot means. UBI-241's collection
// naming fix changed which data sources the binary derives, and with the
// bump off there was no way for that to reach a snapshot whose upstream
// spec happened not to move: Kubernetes regenerated to the identical
// version, the gate saw no change, no PR opened, and the fix could not
// propagate at all. Five other providers would have sailed through
// purely because their specs had drifted that week.
//
// So the answer is not to widen the default but to make the rare case
// explicit. A behaviour-changing release is a deliberate act by whoever
// cut it, and this is how they say so.
func ForceBinaryVersionBump() AssembleOption {
	return func(c *assembleConfig) { c.forceOnBinaryChange = true }
}

func AssembleGroup(repoName string, prev *Snapshot, members map[string]*MemberSnapshot, memberLevels map[string]ChangeLevel, exclude map[string][]string, opts ...AssembleOption) (*Snapshot, error) {
	var cfg assembleConfig
	for _, o := range opts {
		o(&cfg)
	}
	snap := &Snapshot{
		SchemaFormat:             CurrentSchemaFormat,
		Provider:                 repoName,
		Members:                  members,
		Exclude:                  exclude,
		GeneratedByBinaryVersion: BinaryVersion,
	}
	// Where an API is depends on the stack, and the login of ubx's own providers is
	// the one that people have. That is so too for a member of a snapshot that was
	// made before it, and whatever its spec says.
	moved := false
	for name, m := range members {
		at := settings.Address(repoName, m.BaseURL)
		moved = moved || prev != nil && prev.Members[name] != nil && prev.Members[name].BaseURL != at
		login := config.Auth{}
		login.Type, login.Params = auth.Own(repoName, m.Auth.Type, m.Auth.Params)
		same := login.Type == m.Auth.Type && reflect.DeepEqual(login.Params, m.Auth.Params)
		if at != m.BaseURL || !same {
			one := *m
			one.BaseURL, one.Auth = at, login
			members[name] = &one
		}
	}
	var err error
	if snap.Needs, err = needsOf(repoName, members); err != nil {
		return nil, fmt.Errorf("what %q needs: %w", repoName, err)
	}
	if snap.Identity, err = collectIdentity(snap); err != nil {
		return nil, fmt.Errorf("what identifies the resources of %q: %w", repoName, err)
	}

	var version string
	if prev == nil {
		version, err = NextVersion("", Minor)
		if err != nil {
			return nil, err
		}
	} else {
		level := NoChange
		for _, l := range memberLevels {
			if l > level {
				level = l
			}
		}
		for name := range prev.Members {
			if _, stillPresent := members[name]; !stillPresent {
				level = Major
			}
		}
		// UBI-194, narrowed by UBI-249: acquiring GeneratedByBinaryVersion
		// for the FIRST time must force at least a Patch-level bump even
		// when no member's own translated content changed at all.
		// Without this, NextVersion(prev.Version, NoChange) returns
		// prev.Version unmodified, the caller's own "is this newer than
		// what's committed" gate (every real hash-watch.yml in this org)
		// sees no change, and the freshly-stamped value is silently
		// discarded instead of committed -- the exact real, live failure
		// this comment exists to prevent (confirmed against a genuine
		// run: Kubernetes' swagger.json was unchanged, memberLevels
		// reported "none" for both real members, and the assembled group
		// was thrown away with no PR opened, even though it now carried a
		// real value the committed manifest.json still lacked).
		//
		// This deliberately fires ONLY on the absent -> present
		// transition, not on any change of the value. It used to be
		// `prev != BinaryVersion`, which was a one-time bootstrap need
		// generalized into a permanent trigger, and that was wrong:
		// BinaryVersion moves on EVERY ubx-provider-dynamic release
		// whether or not the release changed anything about how
		// snapshots are cut or served, and hash-watch.yml rebuilds the
		// binary fresh on every run. So a single unrelated tag made all
		// eight providers manufacture a schema release whose entire diff
		// was a version string. Each of those then silently staled every
		// ubiquex pin, which nothing watches (UBI-249 found Azure adrift
		// a full major version that way, by hand, days later). The fix
		// removes the recurring source of that drift rather than
		// detecting it afterwards.
		//
		// The bootstrap case this guards is already satisfied for all
		// eight published providers, so in practice this should now never
		// fire again -- but it is kept, not deleted, because a provider
		// onboarded from a genuinely old snapshot would otherwise hit the
		// original discard bug with nothing to catch it.
		if level == NoChange && prev.GeneratedByBinaryVersion == "" && BinaryVersion != "" {
			level = Patch
		}
		// What identifies a resource is part of what is published, and it can
		// change with this code alone. Without a new version nobody would get it.
		if level == NoChange && !maps.EqualFunc(prev.Identity, snap.Identity, slices.Equal) {
			level = Patch
		}
		if level == NoChange && (moved || !snap.Needs.Equal(prev.Needs)) {
			level = Patch
		}
		// The explicit force, off unless the caller asked. See
		// ForceBinaryVersionBump for why this is opt-in rather than the
		// default, and what it cost to learn that.
		if level == NoChange && cfg.forceOnBinaryChange && BinaryVersion != "" && prev.GeneratedByBinaryVersion != BinaryVersion {
			level = Patch
		}
		version, err = NextVersion(prev.Version, level)
		if err != nil {
			return nil, fmt.Errorf("derive next group version for %q: %w", repoName, err)
		}
	}

	snap.Version = version
	return snap, nil
}

// collectIdentity computes the group's own resource-type -> identifying-
// attribute map at generation time, from the same Build every member
// already goes through.
//
// Generation time rather than launch time on purpose: ubx needs this and
// ubx never launches the builders. It reads the snapshot directory and
// otherwise treats members as opaque payload for the provider, which is
// the boundary that keeps schema-format knowledge out of ubx entirely.
// Computing identity here and publishing it as one normalized map is what
// lets ubx consume it without learning to parse CloudFormation, Smithy,
// OpenAPI and discovery documents itself.
//
// Two sources report here. CloudFormation has a primaryIdentifier, which is
// often readOnly and so Computed, and ubx leaves that out of its own guess. For
// OpenAPI it is every parameter of the path that a resource is read at. The last
// one is often an ID that only the API gives, and then it is Computed too. The
// names are the ones that are served, so a group is merged first.
//
// Smithy and discovery documents have theirs as Required attributes, which ubx
// finds by itself.
//
// A CloudFormation member that can't be read again is left out, because ubx has
// its guess for that. For OpenAPI the guess is wrong wherever the API gives the
// ID, so there it is an error.
func collectIdentity(snap *Snapshot) (map[string][]string, error) {
	out := map[string][]string{}
	if src, err := snap.GroupSchemaSource(); err == nil && (src == SchemaSourceOpenAPI || src == SchemaSourceDiscoveryDoc) {
		types, _, _, err := MergeOpenAPIGroup(snap)
		if err != nil {
			return nil, err
		}
		for typeName, rt := range types {
			if ident := rt.IdentityAttrs(); len(ident) > 0 {
				out[typeName] = ident
			}
		}
	}
	for name, member := range snap.Members {
		if member == nil || member.SchemaSource != SchemaSourceCloudFormation {
			continue
		}
		resources, err := LoadCloudFormationMember(name, member)
		if err != nil {
			continue
		}
		for typeName, rt := range resources {
			if ident := rt.IdentityAttrs(); len(ident) > 0 {
				out[typeName] = ident
			}
		}
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

// memberChangeLevel is every Generate<Source>Member's own shared "how
// much did THIS member change against its own prior real content"
// helper -- prevMember == nil (a genuinely new member, whether this is
// the group's first-ever snapshot or a member added to an existing
// group) always contributes Minor at most, the identical real reasoning
// DiffLevel's own doc comment already gives for a nil old.
func memberChangeLevel(prevMember *MemberSnapshot, oldSchemas, newSchemas map[string]*tfprotov6.Schema) ChangeLevel {
	if prevMember == nil {
		return Minor
	}
	return DiffLevel(oldSchemas, newSchemas)
}

// ---------------------------------------------------------------------
// openapi
// ---------------------------------------------------------------------

// GenerateOpenAPIMember fetches name's real, live schema_url ONE real
// time (the one real network call this function makes), verifies it
// needs no further network access to re-parse, builds it in the real
// pipeline mode selects (ModeResource: dynserver.Build; ModeDataSource:
// resourcemap.BuildDataSources -- UBI-186's own real data-source
// discovery, unchanged, the identical pipeline run()'s own live-fetch
// branch already uses when cfg.DataSources is true), and returns a real
// MemberSnapshot plus its own translated schema (for AssembleGroup's own
// cross-member diff) and real ChangeLevel against prevMember.
//
// The real, live verification step matters, not a formality: kin-openapi
// resolves a real spec's own $refs into its own in-memory Value fields as
// it parses (openapi.Load, called here with real network access to
// resolve them), but SchemaRef's own MarshalJSON always re-emits a bare
// {"$ref": "..."} string whenever Ref is set, never the already-resolved
// Value alongside it. Confirmed live, not assumed, for every real
// schema_source = "openapi" provider onboarded so far: Datadog (v1 and
// v2) and Kubernetes have zero external refs. GitHub has exactly 3, all
// three under x-ms-examples (see below), resolved correctly and
// completely by kin-openapi's own real Loader with zero network needed
// on reparse -- GitHub's own already-published snapshot is genuinely
// complete, not silently missing anything (an earlier version of this
// comment claimed GitHub was "entirely internal," which was wrong; left
// here corrected rather than silently fixed, since the wrong claim once
// shipped). Azure is the one real, live-confirmed exception: its own
// real Swagger 2.0 specs split themselves across real, shared files by
// real relative path (sampled live across 16 diverse Azure specs, 100%
// relative, 0% absolute URLs) -- openapi.Bundle (called below, before
// marshaling) rewrites every one of those into a real, local, network-
// free component before this function's own real reparse-verification
// step ever runs, so this function proves the real, marshaled RawSpec
// re-parses with zero network access before ever returning, and returns
// ErrExternalRefsUnsupported, unmistakably, if it still doesn't (a real
// external ref Bundle's own named scope boundary doesn't cover -- see
// its own doc comment -- rather than a silently incomplete snapshot).
//
// x-ms-examples (Azure's own real Swagger vendor extension for
// per-operation example payloads) is real and sizeable -- 23.4% of
// every external ref sampled live across this package's own 16-spec
// Azure sample -- but is deliberately never bundled: it lives entirely
// inside an Operation's own Extensions map, never read by
// internal/schema.Translator's own BuildTopLevel (schema content only),
// so bundling it would only grow the snapshot for zero real benefit.
// GitHub's own 3 external refs happen to be this exact same shape
// (x-ms-examples, confirmed live) -- which is why they resolve cleanly
// on reparse despite Bundle never touching them: kin-openapi's own Load
// already resolves an Operation-level x-ms-examples $ref against real
// network access the identical way it resolves a real schema ref, and
// (unlike SchemaRef) ExampleRef's own MarshalJSON does not re-emit a
// dangling pointer once resolved -- confirmed live before writing this,
// not assumed from kin-openapi's own source.
// wireName, not name, is what gets baked into every generated resource
// or data-source type name (config.Provider.WireName's own doc comment
// has the full real reason these can differ) -- matches run()'s own
// real live-fetch call exactly (dynserver.Build(doc, wireName, cfg) for
// BOTH the resource and data-source branches; UBI-182's own real,
// live-found bug, caught before this session's own merge-group work
// could even validate correctly against it: this function originally
// used name for translation, silently ignoring wire_name entirely,
// producing "kubernetes_ds_"-prefixed data source type names instead of
// the intended, shared "kubernetes_" prefix -- confirmed live against
// the already-generated kubernetes_ds member before landing this fix,
// not assumed).
func GenerateOpenAPIMember(name, wireName, schemaURL string, mode Mode, execCfg config.Provider, prevMember *MemberSnapshot) (*MemberSnapshot, map[string]*tfprotov6.Schema, ChangeLevel, error) {
	var doc *openapi3.T
	var err error
	if execCfg.RedoclyBundle {
		doc, err = openapi.LoadWithRedoclyBundle(schemaURL, execCfg.Name)
	} else {
		doc, err = openapi.Load(schemaURL)
	}
	if err != nil {
		return nil, nil, NoChange, fmt.Errorf("fetch %s: %w", schemaURL, err)
	}
	openapi.Bundle(doc)

	rawSpec, err := json.Marshal(doc)
	if err != nil {
		return nil, nil, NoChange, fmt.Errorf("marshal fetched spec: %w", err)
	}

	if _, err := openapi.Parse(rawSpec, nil); err != nil {
		return nil, nil, NoChange, fmt.Errorf("%w: %s's own real spec has at least one $ref openapi.Bundle's own named scope boundary doesn't cover (its own doc comment has the real list): %v",
			ErrExternalRefsUnsupported, schemaURL, err)
	}
	return OpenAPIMember(name, wireName, schemaURL, rawSpec, doc, mode, execCfg, prevMember)
}

// OpenAPIMember is a member made from a document that is there already. rawSpec
// is doc as the snapshot has it.
func OpenAPIMember(name, wireName, schemaURL string, rawSpec []byte, doc *openapi3.T, mode Mode, execCfg config.Provider, prevMember *MemberSnapshot) (*MemberSnapshot, map[string]*tfprotov6.Schema, ChangeLevel, error) {
	newSchemas, err := buildOpenAPISchemasForMode(doc, wireName, mode, execCfg)
	if err != nil {
		return nil, nil, NoChange, err
	}

	member := &MemberSnapshot{
		SchemaSource:      SchemaSourceOpenAPI,
		Mode:              mode,
		Auth:              execCfg.Auth,
		BaseURL:           execCfg.BaseURL,
		SchemaURL:         schemaURL,
		Retry:             execCfg.Retry,
		Timeouts:          execCfg.Timeouts,
		Resources:         execCfg.Resources,
		WireName:          wireName,
		NamespaceFromTags: execCfg.NamespaceFromTags,
		RawSpec:           rawSpec,
	}

	var oldSchemas map[string]*tfprotov6.Schema
	if prevMember != nil {
		oldSchemas, err = LoadOpenAPIMemberSchemas(name, prevMember)
		if err != nil {
			return nil, nil, NoChange, fmt.Errorf("reconstruct prior member %q's own real schema for diffing: %w", name, err)
		}
	}
	level := memberChangeLevel(prevMember, oldSchemas, newSchemas)

	return member, newSchemas, level, nil
}

func buildOpenAPISchemasForMode(doc *openapi3.T, wireName string, mode Mode, execCfg config.Provider) (map[string]*tfprotov6.Schema, error) {
	switch mode {
	case ModeResource:
		built, _, err := dynserver.Build(doc, wireName, execCfg)
		if err != nil {
			return nil, fmt.Errorf("build resource schemas: %w", err)
		}
		schemas := make(map[string]*tfprotov6.Schema, len(built))
		for typeName, rt := range built {
			schemas[typeName] = rt.Schema
		}
		return schemas, nil
	case ModeDataSource:
		built, _, err := resourcemap.BuildDataSources(doc, wireName, dynserver.InAnswers(doc))
		if err != nil {
			return nil, fmt.Errorf("build data source schemas: %w", err)
		}
		schemas := make(map[string]*tfprotov6.Schema, len(built))
		for typeName, ds := range built {
			schemas[typeName] = ds.Schema
		}
		return schemas, nil
	default:
		return nil, fmt.Errorf("%w: openapi member (wire_name %q) requested mode %q", ErrUnsupportedMode, wireName, mode)
	}
}

// LoadOpenAPIMember is GenerateOpenAPIMember's own real, network-free
// counterpart: re-derives member's own complete, real resource-or-data-
// source map (mode-aware) purely from RawSpec -- zero network calls, the
// SAME real translation the binary already runs at live-fetch time, fed
// frozen bytes instead of a fresh HTTP GET. Deliberately re-translates on
// every call rather than caching the result inside MemberSnapshot itself
// -- see the package doc comment's own account of why (SchemaFormat's
// real promise that a newer binary's own improved translation applies to
// an old, frozen spec unchanged). Reads WireName from member itself
// (falls back to name when empty, matching config.Provider.WireName's
// own "defaults to name" convention and LoadSmithyMember's own identical
// real fallback).
func LoadOpenAPIMember(name string, member *MemberSnapshot) (resources map[string]*dynserver.ResourceType, dataSources map[string]*resourcemap.BuiltDataSource, err error) {
	return (&spec{}).load(name, member)
}

// spec is a specification that is read once, for all the members that have it. A
// provider has most of them in two, one for the resources and one for the data
// sources.
type spec struct {
	doc       *openapi3.T
	discovery *discoverydoc.Document
}

func (s *spec) load(name string, member *MemberSnapshot) (resources map[string]*dynserver.ResourceType, dataSources map[string]*resourcemap.BuiltDataSource, err error) {
	if !member.SchemaSource.translated() {
		return nil, nil, fmt.Errorf("member %q's own schema_source %q is not openapi", name, member.SchemaSource)
	}
	wireName := member.WireName
	if wireName == "" {
		wireName = name
	}
	if err := s.read(member); err != nil {
		return nil, nil, fmt.Errorf("parse member %q's own raw_spec: %w", name, err)
	}
	if s.discovery != nil && member.Mode == ModeDataSource {
		built, _, err := discoverydoc.BuildDataSources(s.discovery, wireName, member.VersionQualifier)
		if err != nil {
			return nil, nil, fmt.Errorf("rebuild member %q's own data source schemas: %w", name, err)
		}
		dataSources = make(map[string]*resourcemap.BuiltDataSource, len(built))
		for typeName, ds := range built {
			dataSources[typeName] = &resourcemap.BuiltDataSource{Schema: ds.Schema}
		}
		return nil, dataSources, nil
	}
	execCfg := config.Provider{
		BaseURL:  member.BaseURL,
		Auth:     member.Auth,
		Retry:    member.Retry,
		Timeouts: member.Timeouts,
	}
	switch member.Mode {
	case ModeResource:
		resources, _, err = dynserver.Build(s.doc, wireName, execCfg)
		if err != nil {
			return nil, nil, fmt.Errorf("rebuild member %q's own resource schemas: %w", name, err)
		}
	case ModeDataSource:
		dataSources, _, err = resourcemap.BuildDataSources(s.doc, wireName, dynserver.InAnswers(s.doc))
		if err != nil {
			return nil, nil, fmt.Errorf("rebuild member %q's own data source schemas: %w", name, err)
		}
	default:
		return nil, nil, fmt.Errorf("%w: openapi member %q has mode %q", ErrUnsupportedMode, name, member.Mode)
	}
	return resources, dataSources, nil
}

// read reads what member needs of the specification and wasn't read yet.
func (s *spec) read(member *MemberSnapshot) (err error) {
	if member.SchemaSource != SchemaSourceDiscoveryDoc {
		if s.doc == nil {
			s.doc, err = openapi.Parse(member.RawSpec, nil)
		}
		return err
	}
	if s.discovery == nil {
		if s.discovery, err = member.discovery(); err != nil {
			return err
		}
	}
	if s.doc == nil && member.Mode != ModeDataSource {
		s.doc, err = s.discovery.OpenAPI()
	}
	return err
}

// loaded is what was made of one member.
type loaded struct {
	resources   map[string]*dynserver.ResourceType
	dataSources map[string]*resourcemap.BuiltDataSource
	err         error
}

// atOnce is how many specifications are read at the same time. Eight make the start
// of Azure no shorter on four cores.
const atOnce = 4

// loadMembers loads the members of a group, each specification once. What comes
// out for a member doesn't depend on what was read before it.
func loadMembers(snap *Snapshot) map[string]*loaded {
	out := map[string]*loaded{}
	type specOf struct {
		source SchemaSource
		sum    [sha256.Size]byte
	}
	same := map[specOf][]string{}
	var order []specOf
	for _, mode := range []Mode{ModeResource, ModeDataSource} {
		for _, name := range snap.MemberNamesByMode(mode) {
			out[name] = &loaded{}
			m := snap.Members[name]
			of := specOf{m.SchemaSource, sha256.Sum256(m.RawSpec)}
			if same[of] == nil {
				order = append(order, of)
			}
			same[of] = append(same[of], name)
		}
	}
	each(len(order), func(i int) {
		var s spec
		for _, name := range same[order[i]] {
			l := out[name]
			l.resources, l.dataSources, l.err = s.load(name, snap.Members[name])
		}
	})
	return out
}

// each calls do for 0 to n-1, atOnce of them at the same time.
func each(n int, do func(i int)) {
	next := make(chan int)
	var all sync.WaitGroup
	for range atOnce {
		all.Go(func() {
			for i := range next {
				do(i)
			}
		})
	}
	for i := range n {
		next <- i
	}
	close(next)
	all.Wait()
}

// NotOffered has the types of an OpenAPI member that aren't offered, each with
// the reason.
func NotOffered(name string, member *MemberSnapshot) (map[string]string, error) {
	out := map[string]string{}
	paths, err := pathsOf(name, member)
	for _, p := range paths {
		if p.Type != "" && p.Why != "" {
			out[p.Type] = p.Why
		}
	}
	return out, err
}

// mayHave says whether a type can be from a member of Azure or Google, which have
// hundreds. Of Azure's it looks only at the paths, because reading all of every
// one takes long.
func mayHave(member *MemberSnapshot, provider, typeName string) bool {
	if typename.Family(provider) == provider {
		return strings.HasPrefix(typeName, provider[:strings.IndexByte(provider+"_", '_')])
	}
	if !strings.HasPrefix(typeName, typename.Family(provider)+"_") {
		return false
	}
	var doc struct {
		Paths map[string]json.RawMessage `json:"paths"`
	}
	at := ""
	if member.SchemaSource == SchemaSourceDiscoveryDoc {
		d, err := member.discovery()
		if err != nil {
			return false
		}
		all, err := d.OpenAPI()
		if err != nil {
			return false
		}
		at, doc.Paths = discoverydoc.At(all), map[string]json.RawMessage{}
		for path := range all.Paths.Map() {
			doc.Paths[path] = nil
		}
	} else if json.Unmarshal(member.RawSpec, &doc) != nil {
		return false
	}
	fixed := typename.FixedNames(provider)
	for path := range doc.Paths {
		address := typename.Address(at + path)
		if fixed.At(address) == typeName || slices.Contains(typename.Names(provider, address), typeName) {
			return true
		}
	}
	return false
}

// WhyNotOffered is the reason for one type of a group, or "". It reads only the
// members that the type can come from.
func WhyNotOffered(snap *Snapshot, typeName string) string {
	for _, name := range snap.MemberNamesByMode(ModeResource) {
		member := snap.Members[name]
		if !mayHave(member, cmp.Or(member.WireName, name), typeName) {
			continue
		}
		if all, err := NotOffered(name, member); err == nil && all[typeName] != "" {
			return all[typeName]
		}
	}
	return ""
}

// LoadOpenAPIMemberSchemas is LoadOpenAPIMember's own thin adapter for
// AssembleGroup's own diffing needs, which only ever wants the converged
// map[string]*tfprotov6.Schema regardless of mode -- avoids every real
// caller of GenerateOpenAPIMember (the diff path specifically) needing to
// know which of resources/dataSources LoadOpenAPIMember actually
// populated.
func LoadOpenAPIMemberSchemas(name string, member *MemberSnapshot) (map[string]*tfprotov6.Schema, error) {
	resources, dataSources, err := LoadOpenAPIMember(name, member)
	if err != nil {
		return nil, err
	}
	if member.Mode == ModeDataSource {
		schemas := make(map[string]*tfprotov6.Schema, len(dataSources))
		for typeName, ds := range dataSources {
			schemas[typeName] = ds.Schema
		}
		return schemas, nil
	}
	schemas := make(map[string]*tfprotov6.Schema, len(resources))
	for typeName, rt := range resources {
		schemas[typeName] = rt.Schema
	}
	return schemas, nil
}

// ErrExternalRefsUnsupported is GenerateOpenAPIMember's own real, named
// sentinel for the one real, explicit scope gap this function refuses to
// paper over -- see its own doc comment.
var ErrExternalRefsUnsupported = fmt.Errorf("spec has external $refs this snapshot format can't yet make network-free")

// ---------------------------------------------------------------------
// cloudformation
// ---------------------------------------------------------------------

// GenerateCloudFormationMember mirrors GenerateOpenAPIMember for AWS's
// real CloudFormation resource-provider schema registry. RawSpec here is
// the whole real map[string]*cloudformation.ResourceSchema the registry
// zip fetch produces, not a single document -- confirmed safe to
// round-trip through plain encoding/json (no kin-openapi-style
// marshal-loses-the-resolved-Value quirk), so no
// ErrExternalRefsUnsupported-style reparse gate is needed here.
//
// mode must be ModeResource: CloudFormation has no real data-source
// concept at all (confirmed directly: zero BuildDataSources/DataSource
// references anywhere in internal/cloudformation) -- ModeDataSource
// fails loud, immediately, before any network access.
func GenerateCloudFormationMember(name, schemaURL string, mode Mode, execCfg config.Provider, prevMember *MemberSnapshot) (*MemberSnapshot, map[string]*tfprotov6.Schema, ChangeLevel, error) {
	if mode != ModeResource {
		return nil, nil, NoChange, fmt.Errorf("%w: cloudformation member %q requested mode %q -- cloudformation has no data-source concept", ErrUnsupportedMode, name, mode)
	}

	files, err := cloudformation.Fetch(schemaURL)
	if err != nil {
		return nil, nil, NoChange, fmt.Errorf("fetch %s: %w", schemaURL, err)
	}

	rawSpec, err := json.Marshal(files)
	if err != nil {
		return nil, nil, NoChange, fmt.Errorf("marshal fetched spec: %w", err)
	}

	newBuilt, _, err := cloudformation.Build(files)
	if err != nil {
		return nil, nil, NoChange, fmt.Errorf("build resource schemas: %w", err)
	}
	newSchemas := make(map[string]*tfprotov6.Schema, len(newBuilt))
	for typeName, rt := range newBuilt {
		newSchemas[typeName] = rt.Schema
	}

	member := &MemberSnapshot{
		SchemaSource: SchemaSourceCloudFormation,
		Mode:         ModeResource,
		Auth:         execCfg.Auth,
		BaseURL:      execCfg.BaseURL,
		SchemaURL:    schemaURL,
		Retry:        execCfg.Retry,
		Timeouts:     execCfg.Timeouts,
		Resources:    execCfg.Resources,
		RawSpec:      rawSpec,
	}

	var oldSchemas map[string]*tfprotov6.Schema
	if prevMember != nil {
		oldBuilt, err := LoadCloudFormationMember(name, prevMember)
		if err != nil {
			return nil, nil, NoChange, fmt.Errorf("reconstruct prior member %q's own real schema for diffing: %w", name, err)
		}
		oldSchemas = make(map[string]*tfprotov6.Schema, len(oldBuilt))
		for typeName, rt := range oldBuilt {
			oldSchemas[typeName] = rt.Schema
		}
	}
	level := memberChangeLevel(prevMember, oldSchemas, newSchemas)

	return member, newSchemas, level, nil
}

// LoadCloudFormationMember is GenerateCloudFormationMember's own real,
// network-free counterpart. name is deliberately unused for the real
// build itself (cloudformation.Build takes no providerName -- each real
// CFN resource's own type name is already fully qualified), kept as a
// parameter only so this function's own signature matches every other
// Load<Source>Member's, and so its own error messages can name which
// member failed.
func LoadCloudFormationMember(name string, member *MemberSnapshot) (map[string]*cloudformation.BuiltResource, error) {
	if member.SchemaSource != SchemaSourceCloudFormation {
		return nil, fmt.Errorf("member %q's own schema_source %q is not cloudformation", name, member.SchemaSource)
	}
	if member.Mode != ModeResource {
		return nil, fmt.Errorf("%w: cloudformation member %q has mode %q -- cloudformation has no data-source concept", ErrUnsupportedMode, name, member.Mode)
	}
	var files map[string]*cloudformation.ResourceSchema
	if err := json.Unmarshal(member.RawSpec, &files); err != nil {
		return nil, fmt.Errorf("parse member %q's own raw_spec: %w", name, err)
	}
	resources, _, err := cloudformation.Build(files)
	if err != nil {
		return nil, fmt.Errorf("rebuild member %q's own resource schemas: %w", name, err)
	}
	return resources, nil
}

// ---------------------------------------------------------------------
// smithy
// ---------------------------------------------------------------------

// GenerateSmithyMember mirrors GenerateOpenAPIMember for AWS's real
// Smithy service models. wireName, not name, is what gets baked into
// every generated resource type name (config.Provider.WireName's own doc
// comment). ModeDataSource uses smithy.BuildDataSources, the identical
// pipeline run()'s own live-fetch branch already uses -- namespaceOverride
// is config.Provider.DataSourceNamespace, plumbed through unchanged, and
// (like the live path) requires re-deriving the model's own *Service via
// smithy.FindService before BuildDataSources can run.
func GenerateSmithyMember(name, wireName, schemaURL, targetPrefix string, mode Mode, namespaceOverride string, execCfg config.Provider, prevMember *MemberSnapshot) (*MemberSnapshot, map[string]*tfprotov6.Schema, ChangeLevel, error) {
	doc, err := smithy.Load(schemaURL)
	if err != nil {
		return nil, nil, NoChange, fmt.Errorf("fetch %s: %w", schemaURL, err)
	}

	rawSpec, err := json.Marshal(doc)
	if err != nil {
		return nil, nil, NoChange, fmt.Errorf("marshal fetched spec: %w", err)
	}

	newSchemas, err := buildSmithySchemasForMode(doc, wireName, mode, namespaceOverride)
	if err != nil {
		return nil, nil, NoChange, err
	}

	member := &MemberSnapshot{
		SchemaSource:        SchemaSourceSmithy,
		Mode:                mode,
		Auth:                execCfg.Auth,
		BaseURL:             execCfg.BaseURL,
		SchemaURL:           schemaURL,
		Retry:               execCfg.Retry,
		Timeouts:            execCfg.Timeouts,
		Resources:           execCfg.Resources,
		WireName:            wireName,
		TargetPrefix:        targetPrefix,
		DataSourceNamespace: namespaceOverride,
		RawSpec:             rawSpec,
	}

	var oldSchemas map[string]*tfprotov6.Schema
	if prevMember != nil {
		oldSchemas, err = LoadSmithyMemberSchemas(name, prevMember)
		if err != nil {
			return nil, nil, NoChange, fmt.Errorf("reconstruct prior member %q's own real schema for diffing: %w", name, err)
		}
	}
	level := memberChangeLevel(prevMember, oldSchemas, newSchemas)

	return member, newSchemas, level, nil
}

func buildSmithySchemasForMode(doc *smithy.Model, wireName string, mode Mode, namespaceOverride string) (map[string]*tfprotov6.Schema, error) {
	switch mode {
	case ModeResource:
		built, _, err := smithy.Build(doc, wireName, smithy.DefaultKnownNames())
		if err != nil {
			return nil, fmt.Errorf("build resource schemas: %w", err)
		}
		schemas := make(map[string]*tfprotov6.Schema, len(built))
		for typeName, rt := range built {
			schemas[typeName] = rt.Schema
		}
		return schemas, nil
	case ModeDataSource:
		svc, err := smithy.FindService(doc)
		if err != nil {
			return nil, fmt.Errorf("find smithy service for data-source discovery: %w", err)
		}
		built, _, err := smithy.BuildDataSources(doc, wireName, svc, namespaceOverride)
		if err != nil {
			return nil, fmt.Errorf("build data source schemas: %w", err)
		}
		schemas := make(map[string]*tfprotov6.Schema, len(built))
		for typeName, ds := range built {
			schemas[typeName] = ds.Schema
		}
		return schemas, nil
	default:
		return nil, fmt.Errorf("%w: smithy member requested mode %q", ErrUnsupportedMode, mode)
	}
}

// LoadSmithyMember is GenerateSmithyMember's own real, network-free
// counterpart. Reads WireName/DataSourceNamespace from member itself
// (falls back to name when WireName is empty, matching
// config.Provider.WireName's own "defaults to name" convention).
func LoadSmithyMember(name string, member *MemberSnapshot) (resources map[string]*smithy.BuiltResource, dataSources map[string]*smithy.BuiltDataSource, err error) {
	if member.SchemaSource != SchemaSourceSmithy {
		return nil, nil, fmt.Errorf("member %q's own schema_source %q is not smithy", name, member.SchemaSource)
	}
	wireName := member.WireName
	if wireName == "" {
		wireName = name
	}
	var doc smithy.Model
	if err := json.Unmarshal(member.RawSpec, &doc); err != nil {
		return nil, nil, fmt.Errorf("parse member %q's own raw_spec: %w", name, err)
	}
	switch member.Mode {
	case ModeResource:
		resources, _, err = smithy.Build(&doc, wireName, smithy.DefaultKnownNames())
		if err != nil {
			return nil, nil, fmt.Errorf("rebuild member %q's own resource schemas: %w", name, err)
		}
	case ModeDataSource:
		var svc *smithy.Service
		svc, err = smithy.FindService(&doc)
		if err != nil {
			return nil, nil, fmt.Errorf("find smithy service for member %q's own data-source discovery: %w", name, err)
		}
		dataSources, _, err = smithy.BuildDataSources(&doc, wireName, svc, member.DataSourceNamespace)
		if err != nil {
			return nil, nil, fmt.Errorf("rebuild member %q's own data source schemas: %w", name, err)
		}
	default:
		return nil, nil, fmt.Errorf("%w: smithy member %q has mode %q", ErrUnsupportedMode, name, member.Mode)
	}
	return resources, dataSources, nil
}

// LoadSmithyMemberSchemas mirrors LoadOpenAPIMemberSchemas -- the
// converged map[string]*tfprotov6.Schema AssembleGroup's own diffing
// needs, regardless of mode.
func LoadSmithyMemberSchemas(name string, member *MemberSnapshot) (map[string]*tfprotov6.Schema, error) {
	resources, dataSources, err := LoadSmithyMember(name, member)
	if err != nil {
		return nil, err
	}
	if member.Mode == ModeDataSource {
		schemas := make(map[string]*tfprotov6.Schema, len(dataSources))
		for typeName, ds := range dataSources {
			schemas[typeName] = ds.Schema
		}
		return schemas, nil
	}
	schemas := make(map[string]*tfprotov6.Schema, len(resources))
	for typeName, rt := range resources {
		schemas[typeName] = rt.Schema
	}
	return schemas, nil
}

// ---------------------------------------------------------------------
// discovery_docs
// ---------------------------------------------------------------------

// GenerateDiscoveryDocMember is GenerateOpenAPIMember for a Discovery document of
// Google. The snapshot has the document as Google writes it, and it is
// translated whenever it is read.
func GenerateDiscoveryDocMember(name, wireName, schemaURL, versionQualifier string, mode Mode, execCfg config.Provider, prevMember *MemberSnapshot) (*MemberSnapshot, map[string]*tfprotov6.Schema, ChangeLevel, error) {
	doc, err := discoverydoc.Load(schemaURL)
	if err != nil {
		return nil, nil, NoChange, fmt.Errorf("fetch %s: %w", schemaURL, err)
	}
	return DiscoveryDocMember(name, wireName, schemaURL, versionQualifier, doc, mode, execCfg, prevMember)
}

// DiscoveryDocMember is GenerateDiscoveryDocMember for a document that is there
// already.
func DiscoveryDocMember(name, wireName, schemaURL, versionQualifier string, doc *discoverydoc.Document, mode Mode, execCfg config.Provider, prevMember *MemberSnapshot) (*MemberSnapshot, map[string]*tfprotov6.Schema, ChangeLevel, error) {
	rawSpec, err := json.Marshal(doc)
	if err != nil {
		return nil, nil, NoChange, fmt.Errorf("marshal fetched spec: %w", err)
	}

	member := &MemberSnapshot{
		SchemaSource:     SchemaSourceDiscoveryDoc,
		Mode:             mode,
		Auth:             execCfg.Auth,
		BaseURL:          execCfg.BaseURL,
		SchemaURL:        schemaURL,
		Retry:            execCfg.Retry,
		Timeouts:         execCfg.Timeouts,
		Resources:        execCfg.Resources,
		WireName:         wireName,
		VersionQualifier: versionQualifier,
		RawSpec:          rawSpec,
	}
	newSchemas, err := LoadOpenAPIMemberSchemas(name, member)
	if err != nil {
		return nil, nil, NoChange, err
	}

	var oldSchemas map[string]*tfprotov6.Schema
	if prevMember != nil {
		oldSchemas, err = LoadOpenAPIMemberSchemas(name, prevMember)
		if err != nil {
			return nil, nil, NoChange, fmt.Errorf("reconstruct prior member %q's own real schema for diffing: %w", name, err)
		}
	}
	level := memberChangeLevel(prevMember, oldSchemas, newSchemas)

	return member, newSchemas, level, nil
}

// translated says whether a type of this source comes from an OpenAPI document,
// as it is or made of a Discovery document.
func (s SchemaSource) translated() bool {
	return s == SchemaSourceOpenAPI || s == SchemaSourceDiscoveryDoc
}

// document is the OpenAPI document of a member.
func (m *MemberSnapshot) document() (*openapi3.T, error) {
	if m.SchemaSource != SchemaSourceDiscoveryDoc {
		return openapi.Parse(m.RawSpec, nil)
	}
	doc, err := m.discovery()
	if err != nil {
		return nil, err
	}
	return doc.OpenAPI()
}

func (m *MemberSnapshot) discovery() (*discoverydoc.Document, error) {
	var doc discoverydoc.Document
	if err := json.Unmarshal(m.RawSpec, &doc); err != nil {
		return nil, err
	}
	return &doc, nil
}
