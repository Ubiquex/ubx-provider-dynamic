// Command ubx-provider-dynamic is UBI-158's own Dynamic Provider: a real
// tfplugin v6 provider binary, launched by ubx exactly like any HashiCorp
// provider (provider.Launch, zero special-casing), that derives its own
// resource schema and CRUD behavior at runtime from a real OpenAPI 3.x
// spec instead of shipping hand-written, per-service Go code.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"maps"
	"os"
	"slices"
	"sort"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6/tf6server"

	"github.com/ubiquex/ubx-provider-dynamic/internal/auth"
	"github.com/ubiquex/ubx-provider-dynamic/internal/cloudformation"
	"github.com/ubiquex/ubx-provider-dynamic/internal/cloudformation/ccapi"
	cfnserver "github.com/ubiquex/ubx-provider-dynamic/internal/cloudformation/server"
	"github.com/ubiquex/ubx-provider-dynamic/internal/config"
	"github.com/ubiquex/ubx-provider-dynamic/internal/discoverydoc"
	"github.com/ubiquex/ubx-provider-dynamic/internal/dynserver"
	"github.com/ubiquex/ubx-provider-dynamic/internal/hosts"
	"github.com/ubiquex/ubx-provider-dynamic/internal/mixedserver"
	"github.com/ubiquex/ubx-provider-dynamic/internal/openapi"
	"github.com/ubiquex/ubx-provider-dynamic/internal/resourcemap"
	"github.com/ubiquex/ubx-provider-dynamic/internal/restexec"
	uschema "github.com/ubiquex/ubx-provider-dynamic/internal/schema"
	"github.com/ubiquex/ubx-provider-dynamic/internal/secret"
	"github.com/ubiquex/ubx-provider-dynamic/internal/settings"
	"github.com/ubiquex/ubx-provider-dynamic/internal/smithy"
	smithyserver "github.com/ubiquex/ubx-provider-dynamic/internal/smithy/server"
	"github.com/ubiquex/ubx-provider-dynamic/internal/smithy/wireexec"
	"github.com/ubiquex/ubx-provider-dynamic/internal/snapshot"
)

// dumpSignalsFlag is a real, plain CLI mode, deliberately NOT part of the
// tfplugin6 RPC surface at all -- go-plugin's own real handshake protocol
// already owns this process's stdout the moment tf6server.Serve starts,
// so a second, real, structured data channel (the constraint/enum signal
// data tfprotov6.SchemaAttribute has no wire field for -- see
// internal/schema/signals.go's own doc comment) can't ride the same
// connection. ubiquex's own cli/dynamicprovider.go launches this exact
// same binary a SECOND time, as a plain subprocess (not through
// provider.Launch's go-plugin handshake), with this flag set, and reads
// its real JSON stdout directly -- the identical real, already-written
// .ubx/config a normal schema-fetch launch uses, just a different real
// entrypoint into the same schema-loading code.
var dumpSignalsFlag = flag.Bool("dump-signals", false, "print real per-resource field enum/constraint signal data as JSON to stdout, instead of serving a tfplugin6 provider, and exit")

// dumpNamespacesFlag is dumpSignalsFlag's own real sibling for a
// genuinely different KIND of signal -- not a per-field constraint (that
// stays FieldSignal's own job), but a per-RESOURCE-TYPE real service
// identity the wire type name alone doesn't carry (UBI-98's own root
// cause: sdk/codegen/ir.ServiceAndLocalName only ever sees the flat
// wire type string, e.g. "aws_instance", and has to mechanically GUESS
// at a namespace by splitting it -- guessing wrong for AWS's own
// historical EC2/VPC bare-name resources and any multi-word real
// service name, both confirmed live this session). Real, authoritative
// per-source-type identity, not derived: CloudFormation's own real
// namespace field (schema_source = "cloudformation", what's actually
// live in production) and Smithy's own real endpointPrefix trait
// (schema_source = "smithy") --
// verified live this session to agree for 178 of 181 real overlapping
// resources (98.3%), the 3 exceptions being the same real cross-service
// collisions already found by other means, not a new disagreement.
// OpenAPI/Discovery-Doc sourced providers (Azure/GCP/Kubernetes/GitHub/
// Datadog) never hit this problem at all -- confirmed live, zero true
// mismatches across all 1,096 real Azure and 1,543 real Google wire
// types -- so they emit a real, honest empty map, the identical "not
// needed here" answer dumpSignalsFlag already gives for a genuinely
// out-of-scope source.
var dumpNamespacesFlag = flag.Bool("dump-namespaces", false, "print real per-resource-type service-identity data (CloudFormation's own namespace field, Smithy's own endpointPrefix trait) as JSON to stdout, instead of serving a tfplugin6 provider, and exit")

// generateSnapshotGroupFlag is a real, plain CLI mode mirroring
// dumpSignalsFlag's own established shape: fetch every real
// [dynamic_providers.<name>] member group-members names, ONE real time
// each, verify each needs no further network access, and write ONE real,
// frozen, whole-group internal/snapshot.Snapshot (its own Members map,
// UBI-182's container format) to the given path -- never serves a
// tfplugin6 provider. UBI-182: replaces the old single-member
// --generate-snapshot entirely -- a provider's real published identity
// (ubiquex's own [dynamic_provider_groups.<x>]'s repo_name) is a GROUP,
// almost never one table, confirmed directly against the live config
// before this change (see internal/snapshot's own package doc comment).
var generateSnapshotGroupFlag = flag.String("generate-snapshot-group", "", "generate a real, frozen GROUP schema snapshot to this DIRECTORY (manifest.json plus one members/<name>.json per real member -- SaveSplit) instead of serving a tfplugin6 provider, and exit -- requires --group-repo-name and --group-members")

// groupRepoNameFlag is generateSnapshotGroupFlag's own required sibling:
// the group's own real published identity (ubiquex's own
// [dynamic_provider_groups.<x>]'s own repo_name, e.g. "kubernetes",
// "aws") -- becomes the written Snapshot's own Provider field, matching
// the real github.com/ubiquex/ubx-schema-<Provider> repo this snapshot
// IS.
var groupRepoNameFlag = flag.String("group-repo-name", "", "the group's own real published identity (e.g. \"kubernetes\") -- required with --generate-snapshot-group")

// groupMembersFlag is generateSnapshotGroupFlag's own other required
// sibling: a comma-separated list of real [dynamic_providers.<name>]
// table names this group bundles (e.g. "datadog,datadog_v2") --
// each name is looked up in THIS process's own .ubx/config (config.Load,
// not LoadNamed -- every named member needs its own real table, not just
// one active name).
var groupMembersFlag = flag.String("group-members", "", "comma-separated [dynamic_providers.<name>] table names this group bundles -- required with --generate-snapshot-group")

// groupExcludeFlag is generateSnapshotGroupFlag's own optional sibling
// carrying UBI-182's own real precedence record: a JSON object, member
// name -> real wire type names that member's own copy loses a
// collision for (the SAME real shape and the SAME real judgment
// ubiquex's own [dynamic_provider_groups.<x>.exclude] table already
// records for codegen -- e.g. Datadog's own real v1/v2 collisions,
// where v1's richer version wins both times). Recorded verbatim onto
// the written Snapshot's own Exclude field (internal/snapshot.AssembleGroup)
// -- this flag is where a caller who already knows a real collision
// (from that SAME config) passes the judgment through, not where one
// gets invented. Omit for a group with no known real collisions.
var groupExcludeFlag = flag.String("group-exclude", "", "JSON object of member name -> real wire type names that member's own copy loses a collision for (mirrors ubiquex's own dynamic_provider_groups exclude table) -- optional with --generate-snapshot-group")

// prevSnapshotFlag is generateSnapshotGroupFlag's own real, optional
// sibling: the PRIOR real group container (if any) to diff the freshly-
// fetched members against, so the new group's own Version is
// mechanically derived (internal/snapshot.AssembleGroup) rather than
// left for a human to guess. Omit for a group's first-ever snapshot.
var prevSnapshotFlag = flag.String("prev-snapshot", "", "DIRECTORY of the prior real GROUP snapshot (manifest.json plus members/) to diff against when deriving the new one's own version (omit for a group's first-ever snapshot)")

// groupListFlag makes the snapshot from a list that cmd/spec-list has written.
var groupListFlag = flag.String("group-list", "", "DIRECTORY with the lists of cmd/spec-list, to make the group from the one of --group-repo-name instead of --group-members -- needs --prev-snapshot, for the address and the login of the API")

// allowDevBinaryFlag is generateSnapshotGroupFlag's own real safety
// gate: refuses to write a snapshot whose own GeneratedByBinaryVersion would
// be the unstamped default "dev" unless explicitly overridden. UBI-229
// follow-up -- four of this org's seven published group snapshots
// (azure, google, aws, datadog) reached "dev" in their own real,
// committed, merged manifest.json with zero friction, because a
// locally-built (unreleased) binary produces a snapshot that is
// byte-for-byte indistinguishable in review from one built by a real,
// tagged release, aside from this one field nobody was checking.
// "dev" is not a real version -- it cannot be resolved by
// provider.AcquireDynamicProviderBinary, and it defeats the entire
// real, unforgeable link GeneratedByBinaryVersion exists to record (see
// BinaryVersion's own doc comment). Local, unreleased builds remain a
// real, legitimate way to iterate on generation before a release
// exists -- this flag is the deliberate, visible escape hatch for
// that case, not a ban on it: passing it is a conscious, grep-able
// choice, unlike today's silent default.
// forceBinaryVersionBumpFlag is for a release that changes WHAT a binary
// derives, not merely which version derived it.
//
// UBI-241 was one, and with the default behaviour it could not reach a
// snapshot whose upstream spec had not moved.
//
// Deliberately opt-in, so UBI-249's default holds. See
// snapshot.ForceBinaryVersionBump for the full account of why the
// unconditional version of this was removed.
var forceBinaryVersionBumpFlag = flag.Bool("force-binary-version-bump", false, "force at least a patch bump when this binary's own version differs from the one that generated the previous snapshot, even if no member content changed -- for a release that changes what the binary derives, not merely which version derived it")

var allowDevBinaryFlag = flag.Bool("allow-dev-binary", false, "allow writing a snapshot whose own min_binary_version would be the unstamped \"dev\" default -- refused by default, since a dev-stamped snapshot cannot be traced to any real, acquirable binary")

// dumpGroupSummaryFlag counts the types of a snapshot for the notes of its release.
// It says no name of a member, because nobody can use a member alone.
var dumpGroupSummaryFlag = flag.String("dump-group-summary", "", "print {\"provider\":..,\"version\":..,\"resources\":N} as JSON for the real GROUP snapshot at this DIRECTORY, and exit -- never names an internal member")

// nameEnvVar is how a launched process learns which [dynamic_providers.<name>]
// table in .ubx/config is its own -- see internal/config's own doc comment
// for why this can't come from the ConfigureProvider RPC. provider.Launch's
// own WithEnv option (already generic, already exists, not added for this
// binary specifically) is Phase 5's real integration mechanism for setting
// this; standalone/validation runs (this ticket's own Phase 1 proof, and
// any manual invocation) set it directly.
const nameEnvVar = "UBX_DYNAMIC_PROVIDER_NAME"

// snapshotPathEnvVar, when set, is THE real fix for the problem this
// whole package exists to solve: a launched process serves a real,
// already-generated snapshot instead of fetching schema_url live -- zero
// network calls at schema resolution time. Checked BEFORE .ubx/config is
// even loaded (unlike every other real schema_source branch below):
// snapshot-driven serving needs none of that table's own
// schema_source/schema_url fields, only Auth/BaseURL/Retry/Timeouts,
// which the snapshot itself already carries (Snapshot's own doc comment
// covers why). UBI-182: servable this way for all four real schema
// sources (was openapi only) -- runServeSnapshot's own switch dispatches
// to the source-appropriate Load<Source> and server construction.
const snapshotPathEnvVar = "UBX_SNAPSHOT_PATH"

// versionFlag prints snapshot.BinaryVersion (this exact build's own
// real, released version -- "dev" for a local, unreleased build) and
// exits -- UBI-194's own real, minimal operational visibility: the same
// real value every snapshot this build generates now stamps into its
// own GeneratedByBinaryVersion, so a real release always has a way to confirm
// what it actually is without decoding a snapshot's own manifest.json.
var versionFlag = flag.Bool("version", false, "print this build's own real, released version (snapshot.BinaryVersion) and exit")

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "ubx-provider-dynamic:", secret.Hide(err.Error()))
		os.Exit(1)
	}
}

func run() error {
	flag.Parse()

	if *versionFlag {
		fmt.Println(snapshot.BinaryVersion)
		return nil
	}

	// Group generation is checked BEFORE the single-name requirement
	// below: it bundles MULTIPLE real [dynamic_providers.<name>] tables
	// into one group container, so it has no single active
	// UBX_DYNAMIC_PROVIDER_NAME to require at all.
	if *generateSnapshotGroupFlag != "" {
		return runGenerateSnapshotGroup(*generateSnapshotGroupFlag, *groupRepoNameFlag, *groupMembersFlag, *prevSnapshotFlag, *groupExcludeFlag, *allowDevBinaryFlag, *forceBinaryVersionBumpFlag)
	}

	// Same real reason as group generation above -- a group summary
	// inspects the WHOLE group container directly, no single active
	// UBX_DYNAMIC_PROVIDER_NAME to require.
	if *dumpGroupSummaryFlag != "" {
		return runDumpGroupSummary(*dumpGroupSummaryFlag)
	}

	name := os.Getenv(nameEnvVar)
	if name == "" {
		return fmt.Errorf("%s must be set to the [dynamic_providers.<name>] table this process represents", nameEnvVar)
	}

	if snapPath := os.Getenv(snapshotPathEnvVar); snapPath != "" {
		// UBI-182: --dump-signals/--dump-namespaces against a pinned
		// snapshot -- previously unreachable (this branch always fell
		// straight to runServeSnapshot, which only ever opens a real
		// tfplugin6 serve, never checks either flag) -- confirmed the
		// real, root gap ubiquex's own cli/dynamicprovider.go named
		// (dynamicProviderSignals' own doc comment: "--dump-signals'
		// own plain-subprocess mode was never wired to snapshot
		// loading"). Checked here, before runServeSnapshot, mirroring
		// every live-fetch branch's own real ordering (build resources,
		// THEN check either flag, THEN fall through to real serving).
		if *dumpSignalsFlag {
			return runDumpSignalsFromSnapshot(name, snapPath)
		}
		if *dumpNamespacesFlag {
			return runDumpNamespacesFromSnapshot(name, snapPath)
		}
		return runServeSnapshot(name, snapPath)
	}

	dir, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("determine working directory: %w", err)
	}

	cfg, err := config.LoadNamed(dir, name)
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}

	// wireName is what gets baked into every resource type name this
	// process produces -- config.Provider.WireName's own doc comment has
	// the full real reason this can differ from name (the table's own
	// key, used for --only targeting and process identity below,
	// unchanged). Defaults to name, matching every prior phase's
	// behavior for the common case where no entry needs the two decoupled.
	wireName := name
	if cfg.WireName != "" {
		wireName = cfg.WireName
	}

	// UBI-158 Phase 4 Checkpoint 2: real per-protocol wire execution
	// (internal/smithy/wireexec) and real SigV4 signing (internal/auth)
	// now both exist and are verified against real AWS -- this binary
	// actually serves a Smithy-sourced provider, completing what
	// Checkpoint 1 discovered/translated/named but deliberately left
	// refusing to serve.
	if cfg.SchemaSource == config.SchemaSourceSmithy {
		smithyDoc, err := smithy.Load(cfg.SchemaURL)
		if err != nil {
			return fmt.Errorf("load Smithy model: %w", err)
		}
		svc, err := smithy.FindService(smithyDoc)
		if err != nil {
			return fmt.Errorf("find Smithy service: %w", err)
		}

		built, notes, err := smithy.Build(smithyDoc, wireName, smithy.DefaultKnownNames())
		if err != nil {
			return fmt.Errorf("build Smithy resource schemas: %w", err)
		}
		for _, n := range notes {
			fmt.Fprintln(os.Stderr, "ubx-provider-dynamic:", n)
		}
		if len(built) == 0 {
			return fmt.Errorf("no CRUD-shaped resources discovered in %s -- nothing to serve", cfg.SchemaURL)
		}
		fmt.Fprintf(os.Stderr, "ubx-provider-dynamic: discovered %d resources from %s (protocol: %s)\n", len(built), cfg.SchemaURL, svc.Protocol)
		for hcName, res := range built {
			fmt.Fprintf(os.Stderr, "ubx-provider-dynamic:   %s (naming: %s)\n", hcName, res.NameStrategy)
		}

		if *dumpSignalsFlag {
			// Real, honest, named gap: Smithy's own real trait system
			// (smithy.api#length/#range/#pattern, its own enum trait) is
			// a genuinely separate real constraint/enum source from
			// OpenAPI's -- internal/schema/signals.go's own CollectSignals
			// only ever walks *openapi3.Schema. Not yet built for Smithy;
			// an empty, real (not error) JSON object is the honest
			// "no signal available for this source yet" answer, matching
			// this whole file's own "skip, don't fail" discipline for a
			// genuinely partial-coverage case.
			fmt.Fprintln(os.Stderr, "ubx-provider-dynamic: --dump-signals: not yet implemented for schema_source = \"smithy\" -- emitting an empty, real result, not an error")
			return json.NewEncoder(os.Stdout).Encode(map[string]map[string]*uschema.FieldSignal{})
		}

		if *dumpNamespacesFlag {
			// smithy.ServiceNamespace is the real, single per-service
			// identity every resource this Build call discovered shares --
			// the same real string naming.go's own Resolve doc comment
			// already establishes as HashiCorp's own real aws_<prefix>_*
			// convention's source of truth. Falls back to ArnNamespace
			// when EndpointPrefix is blank (93 of 430 real services,
			// confirmed live).
			out := make(map[string]string, len(built))
			for hcName := range built {
				out[hcName] = smithy.ServiceNamespace(svc)
			}
			return json.NewEncoder(os.Stdout).Encode(out)
		}

		if (svc.Protocol == smithy.ProtocolAWSJSON10 || svc.Protocol == smithy.ProtocolAWSJSON11) && cfg.TargetPrefix == "" {
			return fmt.Errorf("schema_source = %q: service protocol %s requires target_prefix in [dynamic_providers.%s] config -- see config.Provider.TargetPrefix's own doc comment for why AWS's real Smithy model carries no such field itself", cfg.SchemaSource, svc.Protocol, name)
		}

		authenticator, err := auth.Build(cfg.Auth.Type, cfg.Auth.Params)
		if err != nil {
			return fmt.Errorf("build authenticator: %w", err)
		}
		retryPolicy, err := dynserver.ResolveRetryPolicy(cfg.Retry)
		if err != nil {
			return fmt.Errorf("resolve retry policy: %w", err)
		}
		restClient := restexec.NewClient(cfg.BaseURL, authenticator)
		restClient.Retry = retryPolicy

		wireClient := &wireexec.Client{
			Rest:         restClient,
			Model:        smithyDoc,
			Service:      svc,
			TargetPrefix: cfg.TargetPrefix,
		}
		server := &smithyserver.Server{
			ProviderName: name,
			Settings:     settings.New(name),
			Resources:    built,
			Model:        smithyDoc,
			Wire:         wireClient,
		}
		return tf6server.Serve("registry.terraform.io/ubiquex/"+name, func() tfprotov6.ProviderServer {
			return secret.Serve(server)
		})
	}

	// cloudformation: AWS's real, published CloudFormation resource-
	// provider schema registry (internal/cloudformation's own doc comment
	// has the full real research) -- real, full execution, not
	// schema-layer-only like discoverydoc above: Cloud Control API's own
	// real, fixed operation set (internal/cloudformation/ccapi) makes
	// Create/Read/Update/Delete/List real against ANY real CFN-registered
	// resource type, generic across all of them (no per-service wire
	// protocol work needed, unlike Smithy).
	if cfg.SchemaSource == config.SchemaSourceCloudFormation {
		files, err := cloudformation.Fetch(cfg.SchemaURL)
		if err != nil {
			return fmt.Errorf("fetch CloudFormation registry: %w", err)
		}
		built, notes, err := cloudformation.Build(files)
		if err != nil {
			return fmt.Errorf("build CloudFormation resource schemas: %w", err)
		}
		for _, n := range notes {
			fmt.Fprintf(os.Stderr, "ubx-provider-dynamic: [cloudformation] %s: %s\n", n.TypeName, n.Detail)
		}
		if len(built) == 0 {
			return fmt.Errorf("no resources discovered in %s -- nothing to serve", cfg.SchemaURL)
		}
		fmt.Fprintf(os.Stderr, "ubx-provider-dynamic: discovered %d real CFN resources from %s\n", len(built), cfg.SchemaURL)

		if *dumpSignalsFlag {
			// Real, honest, named gap mirroring Smithy's own identical one
			// above: CFN's own real schema dialect has no separate
			// constraint/enum trait system this package extracts signals
			// from yet.
			fmt.Fprintln(os.Stderr, "ubx-provider-dynamic: --dump-signals: not yet implemented for schema_source = \"cloudformation\" -- emitting an empty, real result, not an error")
			return json.NewEncoder(os.Stdout).Encode(map[string]map[string]*uschema.FieldSignal{})
		}

		if *dumpNamespacesFlag {
			// br.TypeName is the real, full "AWS::<Namespace>::<Type>" CFN
			// typeName -- splitTypeName is this same package's own real,
			// already-tested extraction (cloudformation.go), never a
			// separate reimplementation. Lowercased: CFN's own real
			// namespace strings are PascalCase compounds ("ApiGateway",
			// "AmazonMQ") with no internal separator, and sdk/codegen/ir's
			// own token-accumulation match (UBI-98) compares against a
			// wire type's own already-lowercase snake_case tokens.
			out := make(map[string]string, len(built))
			for resourceTypeName, br := range built {
				ns, _ := cloudformation.SplitTypeName(br.TypeName)
				out[resourceTypeName] = strings.ToLower(ns)
			}
			return json.NewEncoder(os.Stdout).Encode(out)
		}

		authenticator, err := auth.Build(cfg.Auth.Type, cfg.Auth.Params)
		if err != nil {
			return fmt.Errorf("build authenticator: %w", err)
		}
		retryPolicy, err := dynserver.ResolveRetryPolicy(cfg.Retry)
		if err != nil {
			return fmt.Errorf("resolve retry policy: %w", err)
		}
		restClient := restexec.NewClient(cfg.BaseURL, authenticator)
		restClient.Retry = retryPolicy

		server := cfnserver.New(name, built, &ccapi.Client{Rest: restClient})
		server.Settings = settings.New(name)
		return tf6server.Serve("registry.terraform.io/ubiquex/"+name, func() tfprotov6.ProviderServer {
			return secret.Serve(server)
		})
	}

	var doc *openapi3.T
	if cfg.SchemaSource == config.SchemaSourceDiscoveryDoc {
		var google *discoverydoc.Document
		if google, err = discoverydoc.Load(cfg.SchemaURL); err == nil {
			doc, err = google.OpenAPI()
		}
	} else if cfg.RedoclyBundle {
		doc, err = openapi.LoadWithRedoclyBundle(cfg.SchemaURL, cfg.Name)
	} else {
		doc, err = openapi.Load(cfg.SchemaURL)
	}
	if err != nil {
		return fmt.Errorf("load the spec: %w", err)
	}

	resources, notes, err := dynserver.Build(doc, wireName, cfg)
	if err != nil {
		return fmt.Errorf("build resource schemas: %w", err)
	}
	for _, n := range notes {
		fmt.Fprintln(os.Stderr, "ubx-provider-dynamic:", n)
	}
	if len(resources) == 0 {
		return fmt.Errorf("no CRUD-shaped resources discovered in %s -- nothing to serve", cfg.SchemaURL)
	}

	if *dumpSignalsFlag {
		out := make(map[string]map[string]*uschema.FieldSignal, len(resources))
		for typeName, rt := range resources {
			out[typeName] = rt.Signals
		}
		return json.NewEncoder(os.Stdout).Encode(out)
	}

	if *dumpNamespacesFlag {
		// UBI-98: the identical real "already correct by construction"
		// finding as the discoverydoc branch above, verified live this
		// session against all 1,096 real Azure wire types (zero true
		// mismatches) and structurally true for Kubernetes/GitHub/Datadog
		// too (deriveNoun's own real, schema-qualified-name-derived
		// service segment, not a re-split of a foreign legacy name) --
		//
		// UBI-222: this unconditional empty result was real for every
		// provider that never set NamespaceFromTags (true above), but
		// wrong for one that does -- confirmed live, Cloudflare: this
		// branch is the ONLY real code path a genuinely new, still-live
		// (unpinned) OpenAPI provider's own onboarding ever exercises
		// before a real ubx-schema-<name> snapshot exists, yet
		// NamespaceFromTags was only ever wired into
		// snapshot.namespacesFromTags -- the snapshot-GENERATION path
		// (GenerateOpenAPIMember, --generate-snapshot-group), never this
		// one. hop 3 of onboard-provider.md asks a session to check real
		// grouping quality "before moving on" to creating that schema
		// repo -- unreachable for an OpenAPI-sourced provider as this
		// branch stood, since the one flag meant to fix bad grouping had
		// no effect until a snapshot already existed, several hops later
		// than the check it was meant to inform. Mirrors
		// snapshot.namespacesFromTags' own real algorithm exactly (first
		// tag wins, never overwrite an entry already placed), calling
		// resourcemap.Discover a second time here since dynserver.Build
		// already discarded each candidate's own Tags.
		out := map[string]string{}
		if cfg.NamespaceFromTags {
			liveResources, _, err := resourcemap.Discover(doc, wireName)
			if err != nil {
				return fmt.Errorf("resource mapping for namespace derivation: %w", err)
			}
			for _, r := range liveResources {
				if r.ReadOperation == nil || len(r.ReadOperation.Tags) == 0 {
					continue
				}
				if _, exists := out[r.TypeName]; exists {
					continue
				}
				out[r.TypeName] = snapshot.TagToNamespace(r.ReadOperation.Tags[0])
			}
		}
		return json.NewEncoder(os.Stdout).Encode(out)
	}

	authenticator, err := auth.Build(cfg.Auth.Type, cfg.Auth.Params)
	if err != nil {
		return fmt.Errorf("build authenticator: %w", err)
	}

	retryPolicy, err := dynserver.ResolveRetryPolicy(cfg.Retry)
	if err != nil {
		return fmt.Errorf("resolve retry policy: %w", err)
	}
	client := restexec.NewClient(cfg.BaseURL, authenticator)
	client.Retry = retryPolicy

	// UBI-193: Client is now per-resource-type (dynserver.ResourceType's
	// own field, not Server's) -- a live, non-pinned launch always
	// serves exactly ONE [dynamic_providers.<name>] entry, so every
	// real resource type here genuinely does share this one client,
	// unlike a pinned GROUP's own real members, which may not.
	chosen := settings.New(name)
	for _, rt := range resources {
		rt.Client, rt.Settings = client, chosen
	}

	server := &dynserver.Server{
		ProviderName: name,
		Settings:     chosen,
		Resources:    resources,
	}

	return tf6server.Serve("registry.terraform.io/ubiquex/"+name, func() tfprotov6.ProviderServer {
		return secret.Serve(server)
	})
}

// buildMemberClient is UBI-193's own real, per-member client
// construction -- the exact same real steps runServeSnapshot used to
// perform ONCE, group-wide, before this fix (auth.Build, resolve the
// real retry policy, restexec.NewClient), now callable per real
// member so each one's own real BaseURL/Auth is used, never a
// different member's. A real member with Auth.Type == "" (Azure's own
// real 301-of-302 case) builds a real, legitimate "no authentication"
// client -- not an error; that member only fails for real once
// something actually tries to execute against it without real
// credentials, the correct, later failure point.
//
// It sends only to the hosts that the manifest declares, and to one that a setting
// names.
func buildMemberClient(snap *snapshot.Snapshot, name string) (*restexec.Client, error) {
	m := snap.Members[name]
	var declared []string
	if snap.Needs != nil {
		declared = snap.Needs.TalksTo
	}
	may, err := hosts.Allow(declared)
	if err != nil {
		return nil, err
	}
	authenticator, err := logins.of(m.Auth)
	if err != nil {
		return nil, fmt.Errorf("build authenticator: %w", err)
	}
	retryPolicy, err := dynserver.ResolveRetryPolicy(m.Retry)
	if err != nil {
		return nil, fmt.Errorf("resolve retry policy: %w", err)
	}
	client := restexec.NewClient(m.BaseURL, authenticator)
	client.Retry, client.Hosts = retryPolicy, may
	return client, nil
}

// logins are the logins of the members of a snapshot. Google has 540 members and one
// login, and it is asked for once.
var logins = &shared{}

type shared struct {
	made map[string]restexec.Authenticator
}

func (s *shared) of(a config.Auth) (restexec.Authenticator, error) {
	key, err := json.Marshal(a)
	if err != nil {
		return nil, err
	}
	if one, ok := s.made[string(key)]; ok {
		return one, nil
	}
	one, err := auth.Build(a.Type, a.Params)
	if err != nil {
		return nil, err
	}
	if s.made == nil {
		s.made = map[string]restexec.Authenticator{}
	}
	s.made[string(key)] = one
	return one, nil
}

// runServeSnapshot is snapshotPathEnvVar's own real implementation -- the
// literal fix for the problem this whole package exists to solve. Loads
// a real, already-generated GROUP Snapshot from snapPath (snapshot.Load
// already runs CheckFormat, so an out-of-range schema_format refuses
// loudly right here, before any RPC serving begins), picks THIS
// process's own real member back out of the container by name (the
// SAME name every launch already receives via UBX_DYNAMIC_PROVIDER_NAME
// -- Snapshot.Member's own doc comment), re-derives that member's real
// resource map via the source-appropriate
// Load<Source>Member (zero network -- the same real translation the
// live-fetch path runs, just fed frozen RawSpec bytes), and serves it
// through the IDENTICAL real server construction run()'s own matching
// live-fetch branch uses for that source.
func runServeSnapshot(name, snapPath string) error {
	snap, err := snapshot.LoadSplit(snapPath)
	if err != nil {
		return fmt.Errorf("load snapshot %s: %w", snapPath, err)
	}
	// UBI-182 real, follow-up fix: a pinned launch always serves the
	// WHOLE real group under its own real published identity. name here is expected to equal snap.Provider exactly
	// -- a real mismatch means a real misconfiguration (a stray old-style
	// sub-member reference), caught here, loudly, rather than silently
	// resolving a partial or wrong schema.
	if name != snap.Provider {
		return fmt.Errorf("snapshot %s is for group %q, but %s is %q -- a pinned entry always serves the whole real group under its own published identity, not one internal member", snapPath, snap.Provider, nameEnvVar, name)
	}

	// UBI-193's own real fix: no group-wide exec config is resolved here,
	// eagerly, before any RPC is even served -- GetProviderSchema (every
	// RPC schema-fetch/pinning ever calls) never touches a REST client
	// at all, so requiring one real, single, agreed-upon config across
	// EVERY member before serving it was an artificial precondition, not
	// a genuine requirement. Confirmed live: Google's own real 262 members
	// span 163 distinct real base_urls (one shared control-plane endpoint
	// is not a thing GCP has); Azure's own real 302 members have real
	// auth on exactly 1 (the other 301 carry a real, legitimate "no
	// authentication configured" state, not an error). Each real source
	// builder below resolves its own real member's own real exec config
	// directly, per resource type where that's meaningful (openapi), at
	// the point real wire execution is actually attempted -- never at
	// schema-serve time.
	//
	// UBI-193's own second real fix: GroupSchemaSource's own refusal
	// (ErrMixedSchemaSourceGroup) is still real and still correct -- it
	// protects buildServerForSource/every Merge<Source>Group from ever
	// needing to know about a real MIXED group, which is served by
	// internal/mixedserver.
	src, err := snap.GroupSchemaSource()
	if err == nil {
		server, _, err := buildServerForSource(name, snap, src, settings.New(name))
		if err != nil {
			return fmt.Errorf("build server for group %q in snapshot %s: %w", name, snapPath, err)
		}
		fmt.Fprintf(os.Stderr, "ubx-provider-dynamic: serving %q (%s) from real group snapshot %s (version %s, schema_format %d), zero network at schema resolution time\n",
			name, src, snapPath, snap.Version, snap.SchemaFormat)
		return tf6server.Serve("registry.terraform.io/ubiquex/"+name, func() tfprotov6.ProviderServer {
			return secret.Serve(server)
		})
	}
	if !errors.Is(err, snapshot.ErrMixedSchemaSourceGroup) {
		return fmt.Errorf("snapshot %s: %w", snapPath, err)
	}

	server, err := buildMixedSourceServer(name, snap)
	if err != nil {
		return fmt.Errorf("build mixed-source server for group %q in snapshot %s: %w", name, snapPath, err)
	}
	sources := snap.DistinctSources()
	fmt.Fprintf(os.Stderr, "ubx-provider-dynamic: serving %q (mixed: %v) from real group snapshot %s (version %s, schema_format %d), zero network at schema resolution time\n",
		name, sources, snapPath, snap.Version, snap.SchemaFormat)
	return tf6server.Serve("registry.terraform.io/ubiquex/"+name, func() tfprotov6.ProviderServer {
		return secret.Serve(server)
	})
}

// buildServerForSource builds the real tfprotov6.ProviderServer for a
// snapshot ALREADY confirmed single-source (either the whole real group
// genuinely is, or it's SubsetBySource's own real single-source
// subset), plus its schemas, for buildMixedSourceServer.
func buildServerForSource(name string, snap *snapshot.Snapshot, src snapshot.SchemaSource, chosen *settings.Chosen) (server tfprotov6.ProviderServer, schemas map[string]*tfprotov6.Schema, err error) {
	switch src {
	case snapshot.SchemaSourceOpenAPI, snapshot.SchemaSourceDiscoveryDoc:
		return buildOpenAPIServer(name, snap, chosen)
	case snapshot.SchemaSourceCloudFormation:
		return buildCloudFormationServer(name, snap, chosen)
	case snapshot.SchemaSourceSmithy:
		return buildSmithyServer(name, snap, chosen)
	default:
		return nil, nil, fmt.Errorf("group %q's own schema_source %q is not a real, known schema source", name, src)
	}
}

// buildOpenAPIServer builds a real dynserver.Server for an
// openapi-sourced (sub)snapshot -- each real resource type resolves its
// own real client from its own real originating member (UBI-193),
// never one client shared across a whole group whose real members may
// genuinely disagree on BaseURL/Auth (Azure/Google, confirmed live).
// clientCache avoids building the same real member's client twice when
// many resource types share one origin.
func buildOpenAPIServer(name string, snap *snapshot.Snapshot, chosen *settings.Chosen) (tfprotov6.ProviderServer, map[string]*tfprotov6.Schema, error) {
	resources, resourceMemberOf, err := snapshot.MergeOpenAPIGroup(snap)
	if err != nil {
		return nil, nil, err
	}
	if len(resources) == 0 {
		return nil, nil, fmt.Errorf("no resources -- nothing to serve")
	}
	clientCache := map[string]*restexec.Client{}
	for typeName, rt := range resources {
		memberName := resourceMemberOf[typeName]
		client, ok := clientCache[memberName]
		if !ok {
			client, err = buildMemberClient(snap, memberName)
			if err != nil {
				return nil, nil, fmt.Errorf("member %q: %w", memberName, err)
			}
			clientCache[memberName] = client
		}
		rt.Client, rt.Settings = client, chosen
	}
	server := &dynserver.Server{ProviderName: name, Resources: resources, Settings: chosen}
	server.NotOffered = func(typeName string) string { return snapshot.WhyNotOffered(snap, typeName) }
	resourceSchemas := make(map[string]*tfprotov6.Schema, len(resources))
	for typeName, rt := range resources {
		resourceSchemas[typeName] = rt.Schema
	}
	return server, resourceSchemas, nil
}

// buildCloudFormationServer builds a real cfnserver.Server for a
// cloudformation-sourced (sub)snapshot.
//
// cfnserver.Server still carries one real CCAPI client for the whole
// group (unchanged) -- CloudFormation genuinely has no per-resource-type
// divergence TODAY, since this org's own real config has never had more than one real CFN
// member. Resolved from the group's own real member(s)
// directly, sorted, first -- NOT the removed group-wide ExecConfig,
// which used to scan every member indiscriminately. If a real group
// ever does carry more than one real CFN member with genuinely
// different exec config, this would need the same per-type treatment
// dynserver already got -- untested today, confirmed not assumed
// (UBI-193's own scope note).
func buildCloudFormationServer(name string, snap *snapshot.Snapshot, chosen *settings.Chosen) (tfprotov6.ProviderServer, map[string]*tfprotov6.Schema, error) {
	resources, err := snapshot.MergeCloudFormationGroup(snap)
	if err != nil {
		return nil, nil, err
	}
	if len(resources) == 0 {
		return nil, nil, fmt.Errorf("no resources -- nothing to serve")
	}
	cfnMemberNames := snap.MemberNames()
	cfnClient, err := buildMemberClient(snap, cfnMemberNames[0])
	if err != nil {
		return nil, nil, fmt.Errorf("member %q: %w", cfnMemberNames[0], err)
	}
	server := cfnserver.New(name, resources, &ccapi.Client{Rest: cfnClient})
	server.Settings = chosen
	resourceSchemas := make(map[string]*tfprotov6.Schema, len(resources))
	for typeName, br := range resources {
		resourceSchemas[typeName] = br.Schema
	}
	return server, resourceSchemas, nil
}

// buildSmithyServer builds a real smithyserver.Server for a
// smithy-sourced (sub)snapshot. BaseURL/Auth/TargetPrefix all come from
// the one member that MergeSmithyGroup allows.
func buildSmithyServer(name string, snap *snapshot.Snapshot, chosen *settings.Chosen) (tfprotov6.ProviderServer, map[string]*tfprotov6.Schema, error) {
	resources, model, err := snapshot.MergeSmithyGroup(snap)
	if err != nil {
		return nil, nil, err
	}
	if len(resources) == 0 {
		return nil, nil, fmt.Errorf("no resources -- nothing to serve")
	}
	svc, err := smithy.FindService(model)
	if err != nil {
		return nil, nil, fmt.Errorf("find Smithy service: %w", err)
	}
	member := snap.MemberNames()[0]
	smithyClient, err := buildMemberClient(snap, member)
	if err != nil {
		return nil, nil, fmt.Errorf("member %q: %w", member, err)
	}
	wireClient := &wireexec.Client{Rest: smithyClient, Model: model, Service: svc, TargetPrefix: snap.Members[member].TargetPrefix}
	server := &smithyserver.Server{ProviderName: name, Resources: resources, Model: model, Wire: wireClient, Settings: chosen}
	resourceSchemas := make(map[string]*tfprotov6.Schema, len(resources))
	for typeName, br := range resources {
		resourceSchemas[typeName] = br.Schema
	}
	return server, resourceSchemas, nil
}

// buildMixedSourceServer makes one server of a group whose members have several
// sources: one server for each, and mixedserver in front of them. A type of two
// sources is refused, as a type of two members is.
func buildMixedSourceServer(name string, snap *snapshot.Snapshot) (tfprotov6.ProviderServer, error) {
	chosen := settings.New(name)
	resourceSchemas := map[string]*tfprotov6.Schema{}
	resourcePlacedBy := map[string]string{}
	resourceOwner := map[string]tfprotov6.ProviderServer{}

	for _, src := range snap.DistinctSources() {
		sourceName := string(src)
		subSnap := snap.SubsetBySource(src)
		subServer, subResourceSchemas, err := buildServerForSource(name, subSnap, src, chosen)
		if err != nil {
			return nil, fmt.Errorf("source %q: %w", sourceName, err)
		}
		if err := snapshot.MergeMixedSourceSchemas(resourceSchemas, resourcePlacedBy, subResourceSchemas, sourceName, snap.Exclude); err != nil {
			return nil, err
		}
		for typeName, placedSource := range resourcePlacedBy {
			if placedSource == sourceName {
				resourceOwner[typeName] = subServer
			}
		}
	}

	if len(resourceSchemas) == 0 {
		return nil, fmt.Errorf("no resources across any real source -- nothing to serve")
	}

	return &mixedserver.Server{
		ProviderName:    name,
		Settings:        chosen,
		ResourceOwner:   resourceOwner,
		ResourceSchemas: resourceSchemas,
	}, nil
}

// runDumpSignalsFromSnapshot is --dump-signals' own real, snapshot-driven
// counterpart to each live-fetch branch's own identical `if
// *dumpSignalsFlag` check -- UBI-182's real fix for the gap
// ubiquex's own cli/dynamicprovider.go named. Picks name's own member out
// of the real group container first (Snapshot.Member), then mirrors that
// member's own source's real, already-established signal availability
// exactly: an openapi/discoverydoc member carries real,
// per-field signals, and every other one emits a real,
// honest empty map, matching each live-fetch branch's own already-
// documented "not yet implemented" answer.
func runDumpSignalsFromSnapshot(name, snapPath string) error {
	snap, err := snapshot.LoadSplit(snapPath)
	if err != nil {
		return fmt.Errorf("load snapshot %s: %w", snapPath, err)
	}
	if name != snap.Provider {
		return fmt.Errorf("snapshot %s is for group %q, but %s is %q -- a pinned entry always serves the whole real group under its own published identity, not one internal member", snapPath, snap.Provider, nameEnvVar, name)
	}
	src, err := snap.GroupSchemaSource()
	if err != nil {
		return fmt.Errorf("snapshot %s: %w", snapPath, err)
	}

	if src == snapshot.SchemaSourceOpenAPI || src == snapshot.SchemaSourceDiscoveryDoc {
		resources, _, err := snapshot.MergeOpenAPIGroup(snap)
		if err != nil {
			return fmt.Errorf("merge group %q in snapshot %s: %w", name, snapPath, err)
		}
		out := make(map[string]map[string]*uschema.FieldSignal, len(resources))
		for typeName, rt := range resources {
			out[typeName] = rt.Signals
		}
		return json.NewEncoder(os.Stdout).Encode(out)
	}

	fmt.Fprintf(os.Stderr, "ubx-provider-dynamic: --dump-signals: not yet implemented for group %q (%s) -- emitting an empty, real result, not an error\n", name, src)
	return json.NewEncoder(os.Stdout).Encode(map[string]map[string]*uschema.FieldSignal{})
}

// runDumpNamespacesFromSnapshot is --dump-namespaces' own real,
// snapshot-driven entry point -- picks name's own member out of the
// group container, then defers the real per-source (and, for a real
// mixed group like AWS, cross-source) computation to
// snapshot.Namespaces, the same real function Namespaces' own doc
// comment explains, moved there specifically so it's hermetically
// testable (see UBI-199).
func runDumpNamespacesFromSnapshot(name, snapPath string) error {
	snap, err := snapshot.LoadSplit(snapPath)
	if err != nil {
		return fmt.Errorf("load snapshot %s: %w", snapPath, err)
	}
	if name != snap.Provider {
		return fmt.Errorf("snapshot %s is for group %q, but %s is %q -- a pinned entry always serves the whole real group under its own published identity, not one internal member", snapPath, snap.Provider, nameEnvVar, name)
	}
	out, err := snapshot.Namespaces(snap)
	if err != nil {
		return fmt.Errorf("snapshot %s: %w", snapPath, err)
	}
	return json.NewEncoder(os.Stdout).Encode(out)
}

// groupSummary is dumpGroupSummaryFlag's own real output shape --
// deliberately carries no internal member names at all, only the
// group's own real published identity (Provider/Version) and real,
// mechanically-computed counts. See dumpGroupSummaryFlag's own doc
// comment for the real, live finding this exists to fix.
type groupSummary struct {
	Provider  string `json:"provider"`
	Version   string `json:"version"`
	Resources int    `json:"resources"`
}

// runDumpGroupSummary loads snapPath (no UBX_DYNAMIC_PROVIDER_NAME
// needed -- this inspects the whole group directly, the same real
// reason runGenerateSnapshotGroup needs none), dispatches to the
// source-appropriate Merge<Source>Group (the SAME real merge every
// pinned resolution already goes through, not a separate count), and
// prints only Provider/Version/counts -- never a member name.
func runDumpGroupSummary(snapPath string) error {
	snap, err := snapshot.LoadSplit(snapPath)
	if err != nil {
		return fmt.Errorf("load snapshot %s: %w", snapPath, err)
	}
	resources, err := snapshot.Summarize(snap)
	if err != nil {
		return fmt.Errorf("summarize group in snapshot %s: %w", snapPath, err)
	}
	return json.NewEncoder(os.Stdout).Encode(groupSummary{Provider: snap.Provider, Version: snap.Version, Resources: resources})
}

// runGenerateSnapshotGroup is generateSnapshotGroupFlag's own real
// implementation -- UBI-182's group container replacement for the old,
// single-member --generate-snapshot. Loads THIS process's own real
// .ubx/config in full (config.Load, every real [dynamic_providers.<name>]
// table at once -- not LoadNamed's single-active-name lookup, since a
// group genuinely needs several), generates each real named member ONE
// real time via the source-appropriate Generate<Source>Member,
// and assembles them into ONE real, versioned group container
// (AssembleGroup) written to outPath.
func runGenerateSnapshotGroup(outPath, repoName, membersCSV, prevPath, excludeJSON string, allowDevBinary, forceBinaryVersionBump bool) error {
	if repoName == "" {
		return fmt.Errorf("--generate-snapshot-group requires --group-repo-name")
	}
	if membersCSV == "" && prevPath == "" {
		return fmt.Errorf("--generate-snapshot-group requires --group-members (comma-separated [dynamic_providers.<name>] table names), or --prev-snapshot alone to re-derive every member's own generation input from the previous snapshot directly")
	}

	var exclude map[string][]string
	if excludeJSON != "" {
		if err := json.Unmarshal([]byte(excludeJSON), &exclude); err != nil {
			return fmt.Errorf("--group-exclude: invalid JSON: %w", err)
		}
	}

	var prev *snapshot.Snapshot
	if prevPath != "" {
		p, err := snapshot.LoadSplit(prevPath)
		if err != nil {
			return fmt.Errorf("load --prev-snapshot %s: %w", prevPath, err)
		}
		prev = p
	}

	var members map[string]*snapshot.MemberSnapshot
	var levels map[string]snapshot.ChangeLevel
	var err error
	if *groupListFlag != "" {
		members, levels, err = generateGroupMembersFromList(*groupListFlag, repoName, prev)
	} else if membersCSV != "" {
		dir, dirErr := os.Getwd()
		if dirErr != nil {
			return fmt.Errorf("determine working directory: %w", dirErr)
		}
		allProviders, loadErr := config.Load(dir)
		if loadErr != nil {
			return fmt.Errorf("load config: %w", loadErr)
		}
		rawNames := strings.Split(membersCSV, ",")
		members, levels, err = generateGroupMembers(allProviders, rawNames, prev)
	} else {
		// UBI-229: --group-members omitted, --prev-snapshot alone drives
		// generation -- see generateGroupMembersFromSnapshot's own doc
		// comment for the full real reasoning (this is the mode
		// hash-watch.yml uses once it stops carrying its own embedded
		// copy of the live per-member config).
		members, levels, err = generateGroupMembersFromSnapshot(prev)
	}
	if err != nil {
		return err
	}

	var assembleOpts []snapshot.AssembleOption
	if forceBinaryVersionBump {
		assembleOpts = append(assembleOpts, snapshot.ForceBinaryVersionBump())
	}
	group, err := snapshot.AssembleGroup(repoName, prev, members, levels, exclude, assembleOpts...)
	if err != nil {
		return fmt.Errorf("assemble group %q: %w", repoName, err)
	}

	if group.GeneratedByBinaryVersion == "dev" && !allowDevBinary {
		return fmt.Errorf("refusing to write a snapshot with min_binary_version \"dev\" (this build has no real, released version -- pass --allow-dev-binary to write it anyway, a deliberate choice for local iteration, never for anything meant to be committed)")
	}

	if err := snapshot.SaveSplit(outPath, group); err != nil {
		return fmt.Errorf("write snapshot to %s: %w", outPath, err)
	}

	fmt.Fprintf(os.Stderr, "ubx-provider-dynamic: wrote real group snapshot for %q, version %s, schema_format %d, %d member(s) -> %s\n",
		repoName, group.Version, group.SchemaFormat, len(group.Members), outPath)
	return nil
}

// generateGroupMembers generates every real named member for a group,
// collecting every real generation failure instead of stopping at the
// first one -- UBI-229's own real incident (one moved upstream spec
// path blocked a real 302-member cut on a single named failure,
// forcing a separate, out-of-band check of the other 301 to know
// whether more than one had moved) is exactly what this exists to
// shorten: one real run now names every bad member at once, rather
// than a fix-one-rerun-hit-the-next cycle. Still a hard failure
// overall -- a non-nil error here means the caller must not assemble
// or write anything, matching the never-silently-skip rule every
// other real gap-surfacing mechanism in this codebase already follows
// (hash-watch's own error state, ErrDuplicateWireType's fail-loud
// default). A member whose own [dynamic_providers.<name>] table is
// missing from allProviders is collected as a real failure too, not
// treated differently from a live generation error.
func generateGroupMembers(allProviders map[string]config.Provider, rawNames []string, prev *snapshot.Snapshot) (map[string]*snapshot.MemberSnapshot, map[string]snapshot.ChangeLevel, error) {
	members := make(map[string]*snapshot.MemberSnapshot, len(rawNames))
	levels := make(map[string]snapshot.ChangeLevel, len(rawNames))
	var errs []error

	for _, rawName := range rawNames {
		memberName := strings.TrimSpace(rawName)
		cfg, ok := allProviders[memberName]
		if !ok {
			errs = append(errs, fmt.Errorf("--group-members: no [dynamic_providers.%s] table in this process's own .ubx/config", memberName))
			continue
		}
		wireName := memberName
		if cfg.WireName != "" {
			wireName = cfg.WireName
		}

		var prevMember *snapshot.MemberSnapshot
		if prev != nil {
			prevMember = prev.Members[memberName]
		}
		member, level, genErr := generateOneMember(memberName, wireName, cfg, prevMember)
		if genErr != nil {
			errs = append(errs, fmt.Errorf("generate member %q: %w", memberName, genErr))
			continue
		}
		members[memberName] = member
		levels[memberName] = level
		fmt.Fprintf(os.Stderr, "ubx-provider-dynamic: generated member %q (%s), own change level: %s\n", memberName, cfg.SchemaSource, level)
	}

	if len(errs) > 0 {
		return nil, nil, errors.Join(errs...)
	}
	return members, levels, nil
}

// generateOneMember is the one real place every Generate<Source>Member
// dispatch happens -- shared by generateGroupMembers (config-driven,
// reads a live .ubx/config) and generateGroupMembersFromSnapshot
// (snapshot-driven, reads a previously committed group directly). Both
// callers reconstruct the identical config.Provider shape from their
// own real source before calling this; this function does not care
// which source that was.
func generateOneMember(mn, wireName string, cfg config.Provider, prevMember *snapshot.MemberSnapshot) (*snapshot.MemberSnapshot, snapshot.ChangeLevel, error) {
	switch cfg.SchemaSource {
	case config.SchemaSourceOpenAPI:
		member, _, level, err := snapshot.GenerateOpenAPIMember(mn, wireName, cfg.SchemaURL, cfg, prevMember)
		if err != nil {
			return nil, level, err
		}
		missing, err := snapshot.NotOffered(mn, member)
		for _, typeName := range slices.Sorted(maps.Keys(missing)) {
			fmt.Fprintf(os.Stderr, "ubx-provider-dynamic: [openapi] %s: not offered, because %s\n", typeName, missing[typeName])
		}
		return member, level, err
	case config.SchemaSourceCloudFormation:
		member, _, level, err := snapshot.GenerateCloudFormationMember(mn, cfg.SchemaURL, cfg, prevMember)
		return member, level, err
	case config.SchemaSourceSmithy:
		member, _, level, err := snapshot.GenerateSmithyMember(mn, wireName, cfg.SchemaURL, cfg.TargetPrefix, cfg, prevMember)
		return member, level, err
	case config.SchemaSourceDiscoveryDoc:
		member, _, level, err := snapshot.GenerateDiscoveryDocMember(mn, wireName, cfg.SchemaURL, cfg, prevMember)
		return member, level, err
	default:
		return nil, snapshot.NoChange, fmt.Errorf("schema_source %q is not a real, known schema source", cfg.SchemaSource)
	}
}

// generateGroupMembersFromSnapshot regenerates a group directly from
// its own previously committed snapshot, with no live .ubx/config
// involved at all (UBI-229). Every field a live [dynamic_providers.
// <name>] table would have carried is already present on each
// committed member's own MemberSnapshot -- SchemaSource, SchemaURL
// (UBI-222), BaseURL, Auth, Retry, Timeouts, Resources, WireName,
// TargetPrefix, NamespaceFromTags -- exactly the set UBI-182's own doc comment on
// MemberSnapshot says was carried through so a pinned member could be
// "a real, complete replacement" for that table. Before this existed,
// hash-watch.yml for every group-based provider (azure, google, aws)
// had no choice but to carry its own full, separately maintained copy
// of that live config just to know what to re-fetch -- a copy that
// can silently drift from what is actually committed (this is
// precisely what happened: azure_newrelic's own path moved upstream,
// the copy was never updated, and the real committed snapshot was
// never consulted to catch it), and, independent of drift, grew large
// enough on its own to exceed GitHub Actions' own 21000-character
// expression-length limit and fail to parse at all (confirmed
// directly: azure's own embedded config's run block measured 31033
// characters, google's 75678, aws's 164713, all three failing
// workflow_dispatch outright with the identical parser error).
// Iterates prev.Members in sorted key order -- determinism, not
// incidental map order, the same discipline this project's own
// hashing rules already require everywhere else.
func generateGroupMembersFromSnapshot(prev *snapshot.Snapshot) (map[string]*snapshot.MemberSnapshot, map[string]snapshot.ChangeLevel, error) {
	if prev == nil {
		return nil, nil, fmt.Errorf("generateGroupMembersFromSnapshot: prev is nil")
	}

	names := make([]string, 0, len(prev.Members))
	for name := range prev.Members {
		names = append(names, name)
	}
	sort.Strings(names)

	members := make(map[string]*snapshot.MemberSnapshot, len(names))
	levels := make(map[string]snapshot.ChangeLevel, len(names))
	var errs []error

	for _, mn := range names {
		prevMember := prev.Members[mn]
		wireName := mn
		if prevMember.WireName != "" {
			wireName = prevMember.WireName
		}
		cfg := config.Provider{
			Name:              mn,
			SchemaSource:      config.SchemaSourceType(prevMember.SchemaSource),
			SchemaURL:         prevMember.SchemaURL,
			BaseURL:           prevMember.BaseURL,
			Auth:              prevMember.Auth,
			TargetPrefix:      prevMember.TargetPrefix,
			WireName:          prevMember.WireName,
			NamespaceFromTags: prevMember.NamespaceFromTags,
			Retry:             prevMember.Retry,
			Timeouts:          prevMember.Timeouts,
			Resources:         prevMember.Resources,
		}

		member, level, genErr := generateOneMember(mn, wireName, cfg, prevMember)
		if genErr != nil {
			errs = append(errs, fmt.Errorf("regenerate member %q from its own committed snapshot: %w", mn, genErr))
			continue
		}
		members[mn] = member
		levels[mn] = level
		fmt.Fprintf(os.Stderr, "ubx-provider-dynamic: regenerated member %q (%s) from its own committed snapshot, own change level: %s\n", mn, cfg.SchemaSource, level)
	}

	if len(errs) > 0 {
		return nil, nil, errors.Join(errs...)
	}
	return members, levels, nil
}
