// Package dynserver wires layers 1-4 together into a real
// tfprotov6.ProviderServer: resourcemap's discovered resources, schema's
// translated+merged attribute sets, and restexec's real HTTP execution
// against config's own base_url.
package dynserver

import (
	"fmt"
	"slices"
	"sort"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/ubiquex/ubx-provider-dynamic/internal/config"
	"github.com/ubiquex/ubx-provider-dynamic/internal/discoverydoc"
	"github.com/ubiquex/ubx-provider-dynamic/internal/names"
	"github.com/ubiquex/ubx-provider-dynamic/internal/resourcemap"
	"github.com/ubiquex/ubx-provider-dynamic/internal/restexec"
	uschema "github.com/ubiquex/ubx-provider-dynamic/internal/schema"
	"github.com/ubiquex/ubx-provider-dynamic/internal/settings"
)

// ResourceType is one fully-built, ready-to-serve resource: its discovered
// CRUD operations (resourcemap.Resource), its final, merged tfplugin
// schema, and its own resolved UBI-158 Phase 3 execution policy (Timeouts
// are provider-wide, so every ResourceType shares one resolved value;
// Drift is genuinely per-resource-type, resolved from
// cfg.Resources[TypeName] if present, and its zero value ignores and
// normalizes nothing).
type ResourceType struct {
	resourcemap.Resource
	Schema     *tfprotov6.Schema
	ObjectType tftypes.Object
	Timeouts   Timeouts
	Drift      DriftPolicy

	// Client is UBI-193's own real fix: resolved PER RESOURCE TYPE, from
	// that type's own real, originating group member -- never a single
	// Server-wide client shared across every type regardless of origin.
	// A real, live group can have real members with genuinely different
	// BaseURL (Google: 163 distinct real hostnames across 262 real
	// entries, one shared control-plane endpoint is not a thing that
	// exists for GCP) or genuinely different Auth (Azure: 1 of 302 real
	// entries carries real auth, the rest carry none, a real, legitimate
	// "no authentication configured" state, not an error) -- requiring
	// every member to agree before ANY RPC could be served (the prior
	// design, Snapshot.ExecConfig, called unconditionally before
	// GetProviderSchema even though that RPC never touches this field at
	// all) turned real, ordinary per-service divergence into an
	// artificial hard block at schema-serve time. Nil only for a
	// discoverydoc-sourced ResourceType (real wire execution is not
	// built for that source yet, matching run()'s own live-fetch
	// branch); ReadResource/ApplyResourceChange fail loud, at the real
	// point of use, if a real caller ever reaches one of those with Client
	// nil -- the correct failure point, not schema-serve time.
	Client *restexec.Client
	// Settings has what the stack says. It is the one of the server.
	Settings *settings.Chosen

	// Undecided are the attributes that sound like a secret and are on no list of
	// internal/sensitive. They are marked as secrets, and no snapshot is made.
	Undecided []string
	// SaidBy is where the description is from, see internal/about.
	SaidBy string

	// Names has the API's own name for each attribute, at every depth.
	Names names.Tree
	// Create is the request that makes one, and Updates the ones that change it.
	Create  *write
	Updates []*write
	// inOrg makes a repository of GitHub in an organization, and is nil for
	// every other type.
	inOrg *write

	// states are the words that a provisioningState of this type can have, if the
	// spec has them.
	states []string

	// look shows what the create would overwrite. See taken.go.
	look *openapi3.Operation

	// given is the ID of a new one, nil if the user gives it. See given.go.
	given *given

	// shown is the schema of the thing in the answer to a read, and places is
	// where each answer has it. See thing.go.
	shown  *openapi3.Schema
	places map[*openapi3.Operation]place
	who    giver
	whoAt  []string
	// asWritten is where the body of a create has the ID that the user gives.
	asWritten []string
	// own has the attribute of each parameter that the thing itself has under
	// another name. See own.go.
	own map[string]string
	// stands are the attributes that can be left out, because a setting has the
	// value. See stands.go.
	stands []stand

	// Needs has what each operation on the paths of this type wants besides.
	Needs map[*openapi3.Operation]needs

	// PathParamAttr/CreatePathParamAttr map a real URL template parameter
	// name (Resource.PathParams/CreatePathParams' own entries, which MUST
	// stay literal -- restexec.BuildPath matches them against the "{name}"
	// segments actually written in ReadPath/CreatePath, a real template,
	// never renamed) to the SCHEMA ATTRIBUTE name state should actually be
	// read from to get that parameter's own value. Identity for the
	// overwhelming common case (no entry at all -- read the state
	// attribute with the same name as the template parameter); only
	// populated when ensurePathParamsPresent found a genuine name
	// collision and had to synthesize a differently-named attribute (see
	// its own doc comment) or the thing itself has the parameter under
	// another name, like metadata.name (own.go) -- e.g. template parameter "owner" but schema
	// attribute "owner_path", because "owner" itself is already a real,
	// differently-typed response attribute on this type.
	PathParamAttr       map[string]string
	CreatePathParamAttr map[string]string

	// Signals carries the real enum/constraint data uschema.CollectSignals
	// found in this resource's own create-request and read-response
	// OpenAPI schemas, merged into one combined tree (uschema.MergeSignalMaps)
	// the same way merged above already combines createAttrs/readAttrs
	// themselves -- keyed by ToSnakeCase(name) at every level, matching
	// this resource's own Schema attribute names (and therefore
	// ir.Field.WireName, on ubiquex's own side) exactly. nil when the
	// underlying schemas carried no real constraint/enum signal at all,
	// never a placeholder empty map.
	Signals map[string]*uschema.FieldSignal
}

// Build discovers every CRUD-shaped resource in doc and translates each
// one's schema, returning them keyed by TypeName alongside every layer 2/3
// Note collected along the way (translation decisions, skipped/heuristic
// resource-mapping calls) -- the real substance of Phase 1's own "report
// back" requirement. cfg supplies Phase 3's own execution-semantics
// config (retry/timeouts/drift); the retry policy itself is
// resolved by the caller (main.go) directly onto the restexec.Client, not
// here -- Build's own job is per-resource-type policy, retry is
// provider-wide and belongs on the Client that already carries BaseURL/
// Authenticator.
func Build(doc *openapi3.T, providerName string, cfg config.Provider) (map[string]*ResourceType, []string, error) {
	uschema.FindKinds(doc)
	resources, mapNotes, err := resourcemap.Discover(doc, providerName)
	if err != nil {
		return nil, nil, fmt.Errorf("resource mapping: %w", err)
	}

	timeouts, err := resolveTimeouts(cfg.Timeouts)
	if err != nil {
		return nil, nil, fmt.Errorf("resolve timeouts: %w", err)
	}

	var notes []string
	for _, n := range mapNotes {
		notes = append(notes, fmt.Sprintf("[resourcemap] %s: %s", n.Path, n.Detail))
	}

	out := make(map[string]*ResourceType, len(resources))
	for _, res := range resources {
		if why := NotOffered(doc, res); why != "" {
			notes = append(notes, fmt.Sprintf("[build] %s: not offered, because %s", res.TypeName, why))
			continue
		}
		if discoverydoc.OwnOf(res.ReadOperation).Policy != nil {
			rt, err := memberType(res)
			if err != nil {
				return nil, notes, err
			}
			rt.Timeouts, out[res.TypeName] = timeouts, rt
			continue
		}
		tr := uschema.NewTranslator()
		rt := &ResourceType{Resource: res}
		rt.shown = rt.unwrap(doc)

		var createAttrs []*tfprotov6.SchemaAttribute
		var signals map[string]*uschema.FieldSignal
		if reqSchema := resourcemap.RequestBodySchema(res.CreateOperation); reqSchema != nil {
			createAttrs = tr.BuildTopLevel(reqSchema, res.TypeName+".create")
			signals = uschema.MergeSignalMaps(signals, uschema.CollectSignals(reqSchema))
		}

		var readAttrs []*tfprotov6.SchemaAttribute
		if respSchema := rt.shown; respSchema != nil {
			readAttrs = tr.BuildTopLevel(respSchema, res.TypeName+".read")
			signals = uschema.MergeSignalMaps(signals, uschema.CollectSignals(respSchema))
		}

		patch, put := rt.changes(doc)
		for _, op := range []*openapi3.Operation{patch, put} {
			if body := resourcemap.RequestBodySchema(op); rt.usable(op) {
				changes := slices.DeleteFunc(tr.BuildTopLevel(body, res.TypeName+".change"), func(a *tfprotov6.SchemaAttribute) bool { return renames(a.Name, res.PathParams) })
				createAttrs = uschema.AddChanges(createAttrs, changes, readAttrs)
			}
		}
		merged := tr.Merge(createAttrs, readAttrs)
		if len(merged) == 0 {
			notes = append(notes, fmt.Sprintf("[schema] %s: neither the create request body nor the read response yielded any attributes -- skipped, no usable schema", res.TypeName))
			continue
		}

		// A number has no place for a text: the account_id in a query of Cloudflare
		// is another one than the account that the query is in.
		isText := func(param string) bool { return kindOf(doc, res, param) == "string" }
		if rt.who, rt.whoAt = whoGives(doc, res); rt.who == byUser {
			rt.asWritten, rt.whoAt = rt.whoAt, nil
		}
		rt.ownNames(merged)
		pathParamAttr := ensurePathParamsPresent(&merged, rt.others(res.PathParams), isText)
		if len(pathParamAttr) > 0 {
			notes = append(notes, renameNotes(res.TypeName, pathParamAttr)...)
		}
		createPathParamAttr := ensurePathParamsPresent(&merged, rt.others(res.CreatePathParams), isText)
		if len(createPathParamAttr) > 0 {
			notes = append(notes, renameNotes(res.TypeName, createPathParamAttr)...)
		}

		rt.PathParamAttr, rt.CreatePathParamAttr = rt.withOwn(pathParamAttr, res.PathParams), rt.withOwn(createPathParamAttr, res.CreatePathParams)
		rt.giveID(merged)
		rt.findStands(merged)

		block := &tfprotov6.SchemaBlock{Version: 1, Attributes: merged, Description: rt.describe(doc)}
		schemaOut := &tfprotov6.Schema{Version: 1, Block: block}

		objType, ok := block.ValueType().(tftypes.Object)
		if !ok {
			return nil, notes, fmt.Errorf("resource %s: internal error: root schema did not translate to an Object type", res.TypeName)
		}

		for _, n := range tr.Notes {
			notes = append(notes, fmt.Sprintf("[schema] %s.%s: %s", res.TypeName, n.Path, n.Detail))
		}

		resCfg := cfg.Resources[res.TypeName]
		drift, err := resolveDriftPolicy(resCfg.Drift)
		if err != nil {
			return nil, notes, fmt.Errorf("resource %s: resolve drift policy: %w", res.TypeName, err)
		}

		rt.Schema, rt.ObjectType, rt.Signals = schemaOut, objType, signals
		rt.Timeouts, rt.Drift, rt.Needs = timeouts, drift, needsOf(doc, res)
		rt.nameAll(doc)
		rt.markOwned()
		rt.markSecrets()
		rt.lookFor(doc)
		out[res.TypeName] = rt
		notes = append(notes, queryNotes(rt)...)
	}

	return out, notes, nil
}

// renames says whether a property of a change is a new name for the thing, like
// the new_name of a label at GitHub. The thing would be at another address then,
// and the state would have the old one.
func renames(attr string, pathParams []string) bool {
	return len(pathParams) > 0 && attr == "new_"+uschema.ToSnakeCase(pathParams[len(pathParams)-1])
}

// ensurePathParamsPresent guarantees every read-path {param} segment has a
// corresponding, real STRING-or-number attribute in the merged set,
// Required+Computed-free (plain Required string) if the OpenAPI schemas
// themselves never surfaced it as its own named property -- real APIs very
// often don't (GitHub's own "repo" never appears as a field inside the
// repository JSON object itself, only as a path segment), and a CRUD
// executor genuinely cannot build a request URL without them being real,
// settable resource attributes. One that is there and only shown by the API,
// such as the name of an Azure app service plan, is Required too: it isn't sent
// in a body, and the address can't do without it. giveID then takes the one back
// that the API gives and a user can't know.
//
// Real, confirmed finding, UBI-158 Phase 5 (the conformance gate): a path
// parameter's own name can genuinely COLLIDE with an EXISTING, differently
// -typed response attribute -- confirmed live against GitHub's own real
// github_repository: the read path is "/repos/{owner}/{repo}", but
// the response body ALSO carries its own real "owner" field, a nested
// OBJECT (login/id/avatar_url/...), not a string. Before this fix, the
// object attribute silently won -- extractStringAttrs/requestBody then
// failed every real ReadResource/ApplyResourceChange call for this type
// with "attribute type ... cannot be used as a path parameter," a
// complete, structural inability to serve the resource at all, caught via
// this session's own live conformance probes, not by inspection. The fix:
// when the EXISTING attribute at that name is not itself string/number
// (i.e. not something extractStringAttrs could ever use), leave it alone
// (it's real, legitimate response data) and add a DISTINCTLY named
// synthetic path-parameter attribute instead ("<name>_path", extended with
// trailing underscores in the vanishingly unlikely event even THAT
// collides) -- the returned map (template param name -> real attribute
// name) becomes ResourceType.PathParamAttr/CreatePathParamAttr, since
// Resource.PathParams/CreatePathParams themselves must stay literal (they
// match ReadPath/CreatePath's own real "{name}" URL template segments).
func ensurePathParamsPresent(attrs *[]*tfprotov6.SchemaAttribute, pathParams []string, isText func(string) bool) map[string]string {
	have := map[string]*tfprotov6.SchemaAttribute{}
	for _, a := range *attrs {
		have[a.Name] = a
	}
	renames := map[string]string{}
	for _, p := range pathParams {
		if i := slices.IndexFunc(*attrs, func(a *tfprotov6.SchemaAttribute) bool { return a.Description == renamed(p) }); i >= 0 {
			renames[p] = (*attrs)[i].Name // the path of the read has it too
			continue
		}
		if existing, ok := have[p]; ok {
			// existing.Type is nil for a NestedType-shaped attribute (a
			// real, common case -- GitHub's own "owner" is exactly this:
			// a nested single-object attribute, Type unset, NestedType
			// populated instead) -- never usable as a plain string path
			// parameter regardless, so treat nil the same as any other
			// incompatible type rather than panicking on a nil-interface
			// method call.
			if existing.Type != nil && (existing.Type.Is(tftypes.String) || existing.Type.Is(tftypes.Number) && !isText(p)) {
				existing.Required, existing.Optional, existing.Computed = true, false, false
				continue
			}
			// A number and not another underscore: the SDKs make the same
			// OwnerPath of owner_path and owner_path_ (UBI-206).
			newName := p + "_path"
			for n := 2; have[newName] != nil; n++ {
				newName = fmt.Sprintf("%s_path%d", p, n)
			}
			synthetic := &tfprotov6.SchemaAttribute{
				Name:        newName,
				Type:        tftypes.String,
				Required:    true,
				Description: renamed(p),
			}
			*attrs = append(*attrs, synthetic)
			have[newName] = synthetic
			renames[p] = newName
			continue
		}
		synthetic := &tfprotov6.SchemaAttribute{
			Name:        p,
			Type:        tftypes.String,
			Required:    true,
			Description: "path parameter, not part of the API's own resource representation",
		}
		*attrs = append(*attrs, synthetic)
		have[p] = synthetic
	}
	return renames
}

func renamed(param string) string {
	return "path parameter, not part of the API's own resource representation " +
		"(renamed from \"" + param + "\": that name is already used by a differently-typed, real response attribute)"
}

// renameNotes reports every real path-parameter rename ensurePathParamsPresent
// made for typeName -- surfaced the same way every other real, load-bearing
// translation decision in this codebase is (schema.Note, resourcemap.Note),
// never silently applied.
func renameNotes(typeName string, renames map[string]string) []string {
	names := make([]string, 0, len(renames))
	for old := range renames {
		names = append(names, old)
	}
	sort.Strings(names)
	out := make([]string, 0, len(names))
	for _, old := range names {
		out = append(out, fmt.Sprintf("[build] %s: path parameter %q renamed to %q -- %q is already a real, differently-typed response attribute on this type", typeName, old, renames[old], old))
	}
	return out
}
