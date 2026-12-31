// Package server is a real tfprotov6.ProviderServer for
// schema_source = "cloudformation" resources -- execution via AWS Cloud
// Control API (internal/cloudformation/ccapi), mirroring
// internal/smithy/server's own identical real precedent (a genuinely
// different execution model gets its own small server, not shoehorned
// into dynserver.Server's REST-path-shaped CRUD -- see that package's
// own doc comment for the full rationale, which applies here unchanged).
//
// There is no field-level drift or normalize policy for these resources
// (internal/dynserver/policy.go).
//
// A change is an RFC 6902 patch of top-level properties. If something inside an
// object changes, the patch replaces the object as a whole: with every value
// that it has, without the ones that only AWS sets, and without what was taken
// out. A change of something that AWS takes only in a create is refused before
// anything is sent (fixed.go).
package server

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/ubiquex/ubx-provider-dynamic/internal/cloudformation"
	"github.com/ubiquex/ubx-provider-dynamic/internal/cloudformation/ccapi"
	"github.com/ubiquex/ubx-provider-dynamic/internal/names"
	"github.com/ubiquex/ubx-provider-dynamic/internal/restexec"
	"github.com/ubiquex/ubx-provider-dynamic/internal/settings"
	"github.com/ubiquex/ubx-provider-dynamic/internal/unsent"
	"github.com/ubiquex/ubx-provider-dynamic/internal/wait"
	"github.com/ubiquex/ubx-provider-dynamic/internal/wire"
)

// Server is the real tfprotov6.ProviderServer this binary serves when
// schema_source = "cloudformation", wired to Build's own discovered/
// translated resources (internal/cloudformation) and a real ccapi.Client.
type Server struct {
	ProviderName string
	Resources    map[string]*cloudformation.BuiltResource
	// Settings has what the stack says, from ConfigureProvider on.
	Settings *settings.Chosen
	CCAPI    *ccapi.Client

	// PollInterval/PollTimeout govern AwaitTerminal's own real poll loop
	// (ccapi.Client.AwaitTerminal) -- fixed defaults (5s and wait.Limit) are
	// applied by New if left zero; a real, future refinement could make
	// these configurable per [dynamic_providers.<name>.timeouts], the
	// identical real config surface internal/dynserver already exposes,
	// not done this checkpoint (named, not hidden).
	PollInterval time.Duration
	PollTimeout  time.Duration
}

// New returns a ready Server with real, sane poll defaults applied.
func New(providerName string, resources map[string]*cloudformation.BuiltResource, client *ccapi.Client) *Server {
	return &Server{
		ProviderName: providerName,
		Resources:    resources,
		CCAPI:        client,
		PollInterval: 5 * time.Second,
		PollTimeout:  wait.Limit,
	}
}

var plannedPrivateMarker = []byte("ubx-provider-dynamic-cloudformation-planned")

var _ tfprotov6.ProviderServer = (*Server)(nil)

func (s *Server) resourceType(typeName string) (*cloudformation.BuiltResource, error) {
	rt, ok := s.Resources[typeName]
	if !ok {
		return nil, cloudformation.UnknownType(typeName)
	}
	return rt, nil
}

func diagError(summary, detail string) []*tfprotov6.Diagnostic {
	return []*tfprotov6.Diagnostic{{Severity: tfprotov6.DiagnosticSeverityError, Summary: summary, Detail: detail}}
}

// classifyError mirrors dynserver's and smithy/server's own identical
// real classifyRESTError/classifyError -- restated here (the identical
// restexec error type regardless of which real wire protocol produced
// it) rather than importing an unexported helper across a package
// boundary.
func classifyError(op string, err error) (diags []*tfprotov6.Diagnostic, ambiguous error) {
	if restexec.IsTerminal(err) {
		return diagError(op, err.Error()), nil
	}
	return nil, fmt.Errorf("%s: %w", op, err)
}

// --- Provider-level RPCs ---

func (s *Server) GetMetadata(context.Context, *tfprotov6.GetMetadataRequest) (*tfprotov6.GetMetadataResponse, error) {
	names := make([]string, 0, len(s.Resources))
	for name := range s.Resources {
		names = append(names, name)
	}
	sort.Strings(names)
	meta := make([]tfprotov6.ResourceMetadata, 0, len(names))
	for _, name := range names {
		meta = append(meta, tfprotov6.ResourceMetadata{TypeName: name})
	}
	return &tfprotov6.GetMetadataResponse{Resources: meta}, nil
}

func (s *Server) GetProviderSchema(context.Context, *tfprotov6.GetProviderSchemaRequest) (*tfprotov6.GetProviderSchemaResponse, error) {
	resourceSchemas := make(map[string]*tfprotov6.Schema, len(s.Resources))
	for name, rt := range s.Resources {
		resourceSchemas[name] = rt.Schema
	}
	return &tfprotov6.GetProviderSchemaResponse{
		Provider:        settings.Schema(s.ProviderName),
		ResourceSchemas: resourceSchemas,
	}, nil
}

func (s *Server) GetResourceIdentitySchemas(context.Context, *tfprotov6.GetResourceIdentitySchemasRequest) (*tfprotov6.GetResourceIdentitySchemasResponse, error) {
	return &tfprotov6.GetResourceIdentitySchemasResponse{}, nil
}

func (s *Server) ValidateProviderConfig(_ context.Context, req *tfprotov6.ValidateProviderConfigRequest) (*tfprotov6.ValidateProviderConfigResponse, error) {
	return settings.Validate(s.ProviderName, req)
}

func (s *Server) ConfigureProvider(_ context.Context, req *tfprotov6.ConfigureProviderRequest) (*tfprotov6.ConfigureProviderResponse, error) {
	return s.Settings.Configure(s.ProviderName, req)
}

func (s *Server) StopProvider(context.Context, *tfprotov6.StopProviderRequest) (*tfprotov6.StopProviderResponse, error) {
	return &tfprotov6.StopProviderResponse{}, nil
}

// --- Resource RPCs ---

func (s *Server) ValidateResourceConfig(_ context.Context, req *tfprotov6.ValidateResourceConfigRequest) (*tfprotov6.ValidateResourceConfigResponse, error) {
	if _, err := s.resourceType(req.TypeName); err != nil {
		return &tfprotov6.ValidateResourceConfigResponse{Diagnostics: diagError("unknown resource type", err.Error())}, nil
	}
	return &tfprotov6.ValidateResourceConfigResponse{}, nil
}

func (s *Server) UpgradeResourceState(_ context.Context, req *tfprotov6.UpgradeResourceStateRequest) (*tfprotov6.UpgradeResourceStateResponse, error) {
	rt, err := s.resourceType(req.TypeName)
	if err != nil {
		return &tfprotov6.UpgradeResourceStateResponse{Diagnostics: diagError("unknown resource type", err.Error())}, nil
	}
	v, err := req.RawState.UnmarshalWithOpts(rt.ObjectType, tfprotov6.UnmarshalOpts{ValueFromJSONOpts: tftypes.ValueFromJSONOpts{IgnoreUndefinedAttributes: true}})
	if err != nil {
		return &tfprotov6.UpgradeResourceStateResponse{Diagnostics: diagError("upgrade resource state", err.Error())}, nil
	}
	dv, err := tfprotov6.NewDynamicValue(rt.ObjectType, v)
	if err != nil {
		return &tfprotov6.UpgradeResourceStateResponse{Diagnostics: diagError("upgrade resource state", err.Error())}, nil
	}
	return &tfprotov6.UpgradeResourceStateResponse{UpgradedState: &dv}, nil
}

func (s *Server) ImportResourceState(ctx context.Context, req *tfprotov6.ImportResourceStateRequest) (*tfprotov6.ImportResourceStateResponse, error) {
	rt, err := s.resourceType(req.TypeName)
	if err != nil {
		return &tfprotov6.ImportResourceStateResponse{Diagnostics: diagError("unknown resource type", err.Error())}, nil
	}

	region := s.Settings.Values().Get("region") // an import says no other one
	api, err := s.api(region)
	if err != nil {
		return &tfprotov6.ImportResourceStateResponse{Diagnostics: diagError("import resource", err.Error())}, nil
	}
	newVal, diags, ambiguous := s.readFromAPI(ctx, api, rt, req.ID, region, nil)
	if ambiguous != nil {
		return nil, ambiguous
	}
	if diags != nil {
		return &tfprotov6.ImportResourceStateResponse{Diagnostics: diags}, nil
	}
	if newVal == nil {
		return &tfprotov6.ImportResourceStateResponse{Diagnostics: diagError("resource not found", fmt.Sprintf("no %s found for import ID %q", req.TypeName, req.ID))}, nil
	}
	dv, err := tfprotov6.NewDynamicValue(rt.ObjectType, *newVal)
	if err != nil {
		return &tfprotov6.ImportResourceStateResponse{Diagnostics: diagError("encode imported state", err.Error())}, nil
	}
	return &tfprotov6.ImportResourceStateResponse{
		ImportedResources: []*tfprotov6.ImportedResource{{TypeName: req.TypeName, State: &dv}},
	}, nil
}

func (s *Server) ReadResource(ctx context.Context, req *tfprotov6.ReadResourceRequest) (*tfprotov6.ReadResourceResponse, error) {
	rt, err := s.resourceType(req.TypeName)
	if err != nil {
		return &tfprotov6.ReadResourceResponse{Diagnostics: diagError("unknown resource type", err.Error())}, nil
	}
	current, err := req.CurrentState.Unmarshal(rt.ObjectType)
	if err != nil {
		return &tfprotov6.ReadResourceResponse{Diagnostics: diagError("decode current state", err.Error())}, nil
	}
	identifier, err := extractIdentifier(current, rt)
	if err != nil {
		return &tfprotov6.ReadResourceResponse{Diagnostics: diagError("read resource", err.Error())}, nil
	}

	current, region, err := s.placed(current, true)
	if err != nil {
		return &tfprotov6.ReadResourceResponse{Diagnostics: diagError("read resource", err.Error())}, nil
	}
	api, err := s.api(region)
	if err != nil {
		return &tfprotov6.ReadResourceResponse{Diagnostics: diagError("read resource", err.Error())}, nil
	}
	had, err := names.Object(current)
	if err != nil {
		return &tfprotov6.ReadResourceResponse{Diagnostics: diagError("decode current state", err.Error())}, nil
	}
	newVal, diags, ambiguous := s.readFromAPI(ctx, api, rt, identifier, region, had)
	if ambiguous != nil {
		return nil, ambiguous
	}
	if diags != nil {
		return &tfprotov6.ReadResourceResponse{Diagnostics: diags}, nil
	}
	if newVal == nil {
		return &tfprotov6.ReadResourceResponse{}, nil
	}

	dv, err := tfprotov6.NewDynamicValue(rt.ObjectType, *newVal)
	if err != nil {
		return &tfprotov6.ReadResourceResponse{Diagnostics: diagError("encode new state", err.Error())}, nil
	}
	return &tfprotov6.ReadResourceResponse{NewState: &dv}, nil
}

// readFromAPI performs a real GetResource call and decodes its real
// Properties JSON into a tftypes.Value shaped by rt's own real
// ObjectType -- mirrors dynserver's and smithy/server's own identical
// real (nil,nil,nil)/(nil,diags,nil)/(nil,nil,err) contract.
//
// had is what the resource was known to have, for what AWS never shows.
func (s *Server) readFromAPI(ctx context.Context, api *ccapi.Client, rt *cloudformation.BuiltResource, identifier, region string, had map[string]any) (*tftypes.Value, []*tfprotov6.Diagnostic, error) {
	propsJSON, err := api.GetResource(ctx, rt.TypeName, identifier)
	if err != nil {
		// ccapi.IsNotFound, not restexec.IsNotFound: CCAPI speaks
		// awsJson1_0 and reports a missing resource as HTTP 400 carrying
		// a "__type" of ResourceNotFoundException, never a 404. The 404
		// check never fired, so ReadResource's own "gone" branch below
		// (newVal == nil) was unreachable for a deleted resource and the
		// read surfaced a hard provider error instead, making every
		// out-of-band deletion invisible to ubx.
		if ccapi.IsNotFound(err) {
			return nil, nil, nil
		}
		diags, ambiguous := classifyError("read resource", err)
		return nil, diags, ambiguous
	}
	var raw any
	dec := json.NewDecoder(strings.NewReader(string(propsJSON)))
	dec.UseNumber()
	if err := dec.Decode(&raw); err != nil {
		return nil, diagError("decode CCAPI response", err.Error()), nil
	}
	answer := names.KeepHidden(names.ToAttributes(raw, rt.WireNames), had, rt.WireNames)
	if m, ok := answer.(map[string]any); ok && region != "" {
		m[cloudformation.Region] = region
	}
	v, err := wire.FromJSON(answer, rt.ObjectType)
	if err != nil {
		return nil, diagError("decode CCAPI response into schema", err.Error()), nil
	}
	return &v, nil, nil
}

// PlanResourceChange plans what was proposed, and says what of it takes a new
// resource. ApplyResourceChange refuses the same, because a client can apply
// without a plan, and ubx does for a change.
func (s *Server) PlanResourceChange(_ context.Context, req *tfprotov6.PlanResourceChangeRequest) (*tfprotov6.PlanResourceChangeResponse, error) {
	rt, err := s.resourceType(req.TypeName)
	if err != nil {
		return &tfprotov6.PlanResourceChangeResponse{Diagnostics: diagError("unknown resource type", err.Error())}, nil
	}
	out := &tfprotov6.PlanResourceChangeResponse{PlannedPrivate: plannedPrivateMarker}
	if out.PlannedState, err = s.planned(rt, req); err != nil {
		return &tfprotov6.PlanResourceChangeResponse{Diagnostics: diagError("plan resource", err.Error())}, nil
	}
	if out.RequiresReplace, err = names.Replaces(req.PriorState, req.ProposedNewState, rt.ObjectType, rt.WireNames, s.stays); err != nil {
		return &tfprotov6.PlanResourceChangeResponse{Diagnostics: diagError("plan resource", err.Error())}, nil
	}
	return out, nil
}

// planned is what is proposed, with the region that it will be in.
func (s *Server) planned(rt *cloudformation.BuiltResource, req *tfprotov6.PlanResourceChangeRequest) (*tfprotov6.DynamicValue, error) {
	proposed, err := req.ProposedNewState.Unmarshal(rt.ObjectType)
	if err != nil || proposed.IsNull() {
		return req.ProposedNewState, err
	}
	prior, err := req.PriorState.Unmarshal(rt.ObjectType)
	if err != nil {
		return nil, err
	}
	if !prior.IsNull() {
		_, proposed, err = s.stays(prior, proposed)
	} else {
		var region string
		if proposed, region, err = s.placed(proposed, false); err == nil {
			_, err = s.api(region)
		}
	}
	if err != nil {
		return nil, err
	}
	out, err := tfprotov6.NewDynamicValue(rt.ObjectType, proposed)
	return &out, err
}

func (s *Server) ApplyResourceChange(ctx context.Context, req *tfprotov6.ApplyResourceChangeRequest) (*tfprotov6.ApplyResourceChangeResponse, error) {
	rt, err := s.resourceType(req.TypeName)
	if err != nil {
		return unsent.Refuse("unknown resource type", err.Error())
	}
	priorNull, err := req.PriorState.IsNull()
	if err != nil {
		return unsent.Refuse("decode prior state", err.Error())
	}
	plannedNull, err := req.PlannedState.IsNull()
	if err != nil {
		return unsent.Refuse("decode planned state", err.Error())
	}
	switch {
	case plannedNull:
		return s.applyDestroy(ctx, rt, req)
	case priorNull:
		return s.applyCreate(ctx, rt, req)
	default:
		return s.applyUpdate(ctx, rt, req)
	}
}

func (s *Server) applyCreate(ctx context.Context, rt *cloudformation.BuiltResource, req *tfprotov6.ApplyResourceChangeRequest) (*tfprotov6.ApplyResourceChangeResponse, error) {
	planned, err := req.PlannedState.Unmarshal(rt.ObjectType)
	if err != nil {
		return unsent.Refuse("decode planned state", err.Error())
	}
	planned, region, err := s.placed(planned, true)
	if err != nil {
		return unsent.Refuse("create resource", err.Error())
	}
	desiredJSON, err := desiredStateJSON(planned, rt)
	if err != nil {
		return unsent.Refuse("create resource", err.Error())
	}

	api, err := s.change(ctx, region)
	if err != nil {
		return unsent.Refuse("create resource", err.Error())
	}
	pe, err := api.CreateResource(ctx, rt.TypeName, desiredJSON)
	if err != nil {
		diags, ambiguous := classifyError("create resource", err)
		if ambiguous != nil {
			return nil, ambiguous
		}
		return &tfprotov6.ApplyResourceChangeResponse{Diagnostics: diags}, nil
	}

	final, diags, ambiguous := s.finalizeAfterWrite(ctx, api, rt, pe, region, tftypes.NewValue(rt.ObjectType, nil), planned)
	if ambiguous != nil {
		return nil, ambiguous
	}
	if diags != nil {
		return &tfprotov6.ApplyResourceChangeResponse{Diagnostics: diags}, nil
	}
	dv, err := tfprotov6.NewDynamicValue(rt.ObjectType, final)
	if err != nil {
		return &tfprotov6.ApplyResourceChangeResponse{Diagnostics: diagError("encode new state", err.Error())}, nil
	}
	return &tfprotov6.ApplyResourceChangeResponse{NewState: &dv}, nil
}

func (s *Server) applyUpdate(ctx context.Context, rt *cloudformation.BuiltResource, req *tfprotov6.ApplyResourceChangeRequest) (*tfprotov6.ApplyResourceChangeResponse, error) {
	prior, err := req.PriorState.Unmarshal(rt.ObjectType)
	if err != nil {
		return unsent.Refuse("decode prior state", err.Error())
	}
	planned, err := req.PlannedState.Unmarshal(rt.ObjectType)
	if err != nil {
		return unsent.Refuse("decode planned state", err.Error())
	}
	if prior, planned, err = s.stays(prior, planned); err != nil {
		return unsent.Refuse("update resource", err.Error())
	}
	identifier, err := extractIdentifier(prior, rt)
	if err != nil {
		return unsent.Refuse("update resource", err.Error())
	}
	fixed, err := names.FixedChanges(prior, planned, rt.WireNames)
	if err != nil {
		return unsent.Refuse("update resource", err.Error())
	}
	if len(fixed) > 0 {
		return unsent.Refuse("fixed at creation", names.WhyFixed("AWS", rt.TypeName, fixed, prior, rt.WireNames))
	}
	hidden, err := hiddenTakenOut(prior, planned, rt)
	if err != nil {
		return unsent.Refuse("update resource", err.Error())
	}
	if len(hidden) > 0 {
		return unsent.Refuse("can't be taken out", fmt.Sprintf(
			"AWS never shows %s of %s and takes only a new value for it, so it can't be taken out. Nothing was sent.", strings.Join(hidden, ", "), rt.TypeName))
	}
	patchJSON, err := buildPatch(prior, planned, rt)
	if err != nil {
		return unsent.Refuse("update resource", err.Error())
	}
	if patchJSON == "[]" {
		why, err := names.NothingSent(prior, planned, rt.WireNames, "AWS")
		if err != nil {
			return unsent.Refuse("update resource", err.Error())
		}
		if why != "" {
			return unsent.Refuse("nothing to change", why)
		}
		return &tfprotov6.ApplyResourceChangeResponse{NewState: req.PriorState}, nil
	}

	_, region, err := s.placed(prior, true)
	if err != nil {
		return unsent.Refuse("update resource", err.Error())
	}
	api, err := s.change(ctx, region)
	if err != nil {
		return unsent.Refuse("update resource", err.Error())
	}
	pe, err := api.UpdateResource(ctx, rt.TypeName, identifier, patchJSON)
	if err != nil {
		diags, ambiguous := classifyError("update resource", err)
		if ambiguous != nil {
			return nil, ambiguous
		}
		return &tfprotov6.ApplyResourceChangeResponse{Diagnostics: diags}, nil
	}

	final, diags, ambiguous := s.finalizeAfterWrite(ctx, api, rt, pe, region, prior, planned)
	if ambiguous != nil {
		return nil, ambiguous
	}
	if diags != nil {
		return &tfprotov6.ApplyResourceChangeResponse{Diagnostics: diags}, nil
	}
	dv, err := tfprotov6.NewDynamicValue(rt.ObjectType, final)
	if err != nil {
		return &tfprotov6.ApplyResourceChangeResponse{Diagnostics: diagError("encode new state", err.Error())}, nil
	}
	return &tfprotov6.ApplyResourceChangeResponse{NewState: &dv}, nil
}

func (s *Server) applyDestroy(ctx context.Context, rt *cloudformation.BuiltResource, req *tfprotov6.ApplyResourceChangeRequest) (*tfprotov6.ApplyResourceChangeResponse, error) {
	if len(req.PlannedPrivate) == 0 {
		return unsent.Refuse(
			"destroy called without PlannedPrivate",
			"a real destroy requires a prior PlanResourceChange call -- this provider refuses to silently no-op",
		)
	}
	prior, err := req.PriorState.Unmarshal(rt.ObjectType)
	if err != nil {
		return unsent.Refuse("decode prior state", err.Error())
	}
	identifier, err := extractIdentifier(prior, rt)
	if err != nil {
		return unsent.Refuse("destroy resource", err.Error())
	}

	_, region, err := s.placed(prior, true)
	if err != nil {
		return unsent.Refuse("destroy resource", err.Error())
	}
	api, err := s.change(ctx, region)
	if err != nil {
		return unsent.Refuse("destroy resource", err.Error())
	}
	pe, err := api.DeleteResource(ctx, rt.TypeName, identifier)
	if err != nil {
		// Already gone is success, not failure. ubx ship is idempotent by
		// contract (docs/executor.md), and a destroy that has to be
		// retried after the delete itself succeeded, or that races an
		// out-of-band deletion, must converge rather than wedge the
		// proposal. Same classification gap as the read above: without
		// it, CCAPI's 400-with-__type answer read as a hard error.
		if ccapi.IsNotFound(err) {
			// Same empty response the normal destroy success returns
			// below, so "already gone" and "just deleted it" are
			// indistinguishable to the caller, which is the point.
			return &tfprotov6.ApplyResourceChangeResponse{}, nil
		}
		diags, ambiguous := classifyError("destroy resource", err)
		if ambiguous != nil {
			return nil, ambiguous
		}
		return &tfprotov6.ApplyResourceChangeResponse{Diagnostics: diags}, nil
	}
	if pe != nil && pe.RequestToken != "" {
		final, err := api.AwaitTerminal(ctx, pe.RequestToken, s.PollInterval, s.PollTimeout)
		if err != nil {
			return nil, fmt.Errorf("destroy resource: %w", err)
		}
		if final.OperationStatus == "FAILED" {
			return &tfprotov6.ApplyResourceChangeResponse{Diagnostics: diagError("destroy resource failed", final.StatusMessage)}, nil
		}
	}
	return &tfprotov6.ApplyResourceChangeResponse{}, nil
}

// finalizeAfterWrite polls pe's own real RequestToken to a real terminal
// status (ccapi.Client.AwaitTerminal), then performs one real GetResource
// read for the final, authoritative property values -- CCAPI's own real
// ProgressEvent.ResourceModel is sometimes present but not guaranteed
// complete (confirmed against the real botocore docs: "may be available
// before the resource operation has reached SUCCESS"), so a real read
// afterward, not the progress event's own body, is this package's real
// source of truth, mirroring dynserver's and smithy/server's own
// identical real "read after write" discipline.
func (s *Server) finalizeAfterWrite(ctx context.Context, api *ccapi.Client, rt *cloudformation.BuiltResource, pe *ccapi.ProgressEvent, region string, prior, planned tftypes.Value) (tftypes.Value, []*tfprotov6.Diagnostic, error) {
	if pe == nil || pe.RequestToken == "" {
		return planned, nil, nil
	}
	final, err := api.AwaitTerminal(ctx, pe.RequestToken, s.PollInterval, s.PollTimeout)
	if err != nil {
		return tftypes.Value{}, nil, err
	}
	if final.OperationStatus == "FAILED" {
		return tftypes.Value{}, diagError("resource operation failed", final.StatusMessage), nil
	}

	identifier := final.Identifier
	if identifier == "" {
		var err error
		identifier, err = extractIdentifier(planned, rt)
		if err != nil {
			return tftypes.Value{}, diagError("resolve identifier after write", err.Error()), nil
		}
	}
	has, err := names.AfterWrite(prior, planned)
	if err != nil {
		return tftypes.Value{}, diagError("encode planned state", err.Error()), nil
	}
	newVal, diags, ambiguous := s.readFromAPI(ctx, api, rt, identifier, region, has)
	if ambiguous != nil {
		return tftypes.Value{}, nil, ambiguous
	}
	if diags != nil {
		// The change is made, so this isn't its failure.
		return tftypes.Value{}, nil, fmt.Errorf("AWS did the change, and what is there now can't be read: %s: %s", diags[0].Summary, diags[0].Detail)
	}
	if newVal == nil {
		return tftypes.Value{}, diagError("resource operation completed", "the resource could not be found by a real read afterward"), nil
	}
	return *newVal, nil, nil
}

// --- Not supported (advertised capabilities are all false/zero) ---

func (s *Server) MoveResourceState(context.Context, *tfprotov6.MoveResourceStateRequest) (*tfprotov6.MoveResourceStateResponse, error) {
	return &tfprotov6.MoveResourceStateResponse{Diagnostics: diagError("not supported", "this provider does not support MoveResourceState")}, nil
}

func (s *Server) UpgradeResourceIdentity(context.Context, *tfprotov6.UpgradeResourceIdentityRequest) (*tfprotov6.UpgradeResourceIdentityResponse, error) {
	return &tfprotov6.UpgradeResourceIdentityResponse{Diagnostics: diagError("not supported", "this provider does not use resource identity")}, nil
}

func (s *Server) GenerateResourceConfig(context.Context, *tfprotov6.GenerateResourceConfigRequest) (*tfprotov6.GenerateResourceConfigResponse, error) {
	return &tfprotov6.GenerateResourceConfigResponse{Diagnostics: diagError("not supported", "this provider does not support GenerateResourceConfig")}, nil
}

func (s *Server) ValidateDataResourceConfig(context.Context, *tfprotov6.ValidateDataResourceConfigRequest) (*tfprotov6.ValidateDataResourceConfigResponse, error) {
	return &tfprotov6.ValidateDataResourceConfigResponse{Diagnostics: diagError("not supported", "this provider defines no data sources")}, nil
}

func (s *Server) ReadDataSource(context.Context, *tfprotov6.ReadDataSourceRequest) (*tfprotov6.ReadDataSourceResponse, error) {
	return &tfprotov6.ReadDataSourceResponse{Diagnostics: diagError("not supported", "this provider defines no data sources")}, nil
}

func (s *Server) CallFunction(context.Context, *tfprotov6.CallFunctionRequest) (*tfprotov6.CallFunctionResponse, error) {
	return &tfprotov6.CallFunctionResponse{Error: &tfprotov6.FunctionError{Text: "this provider defines no functions"}}, nil
}

func (s *Server) GetFunctions(context.Context, *tfprotov6.GetFunctionsRequest) (*tfprotov6.GetFunctionsResponse, error) {
	return &tfprotov6.GetFunctionsResponse{}, nil
}

func (s *Server) ValidateEphemeralResourceConfig(context.Context, *tfprotov6.ValidateEphemeralResourceConfigRequest) (*tfprotov6.ValidateEphemeralResourceConfigResponse, error) {
	return &tfprotov6.ValidateEphemeralResourceConfigResponse{Diagnostics: diagError("not supported", "this provider defines no ephemeral resources")}, nil
}

func (s *Server) OpenEphemeralResource(context.Context, *tfprotov6.OpenEphemeralResourceRequest) (*tfprotov6.OpenEphemeralResourceResponse, error) {
	return &tfprotov6.OpenEphemeralResourceResponse{Diagnostics: diagError("not supported", "this provider defines no ephemeral resources")}, nil
}

func (s *Server) RenewEphemeralResource(context.Context, *tfprotov6.RenewEphemeralResourceRequest) (*tfprotov6.RenewEphemeralResourceResponse, error) {
	return &tfprotov6.RenewEphemeralResourceResponse{Diagnostics: diagError("not supported", "this provider defines no ephemeral resources")}, nil
}

func (s *Server) CloseEphemeralResource(context.Context, *tfprotov6.CloseEphemeralResourceRequest) (*tfprotov6.CloseEphemeralResourceResponse, error) {
	return &tfprotov6.CloseEphemeralResourceResponse{Diagnostics: diagError("not supported", "this provider defines no ephemeral resources")}, nil
}
