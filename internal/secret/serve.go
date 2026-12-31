package secret

import (
	"context"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
)

// Serve is a server whose answers have no login in their errors and warnings. It has
// each method itself and not by embedding, so that a new one can't be forgotten.
func Serve(s tfprotov6.ProviderServer) tfprotov6.ProviderServer { return served{s} }

type served struct{ s tfprotov6.ProviderServer }

func hide(all []*tfprotov6.Diagnostic) {
	for _, d := range all {
		if d == nil {
			continue
		}
		if s := Hide(d.Summary); s != d.Summary {
			d.Summary = s
		}
		if s := Hide(d.Detail); s != d.Detail {
			d.Detail = s
		}
	}
}

func (x served) GetMetadata(ctx context.Context, req *tfprotov6.GetMetadataRequest) (*tfprotov6.GetMetadataResponse, error) {
	resp, err := x.s.GetMetadata(ctx, req)
	if resp != nil {
		hide(resp.Diagnostics)
	}
	return resp, Error(err)
}

func (x served) GetProviderSchema(ctx context.Context, req *tfprotov6.GetProviderSchemaRequest) (*tfprotov6.GetProviderSchemaResponse, error) {
	resp, err := x.s.GetProviderSchema(ctx, req)
	if resp != nil {
		hide(resp.Diagnostics)
	}
	return resp, Error(err)
}

func (x served) GetResourceIdentitySchemas(ctx context.Context, req *tfprotov6.GetResourceIdentitySchemasRequest) (*tfprotov6.GetResourceIdentitySchemasResponse, error) {
	resp, err := x.s.GetResourceIdentitySchemas(ctx, req)
	if resp != nil {
		hide(resp.Diagnostics)
	}
	return resp, Error(err)
}

func (x served) ValidateProviderConfig(ctx context.Context, req *tfprotov6.ValidateProviderConfigRequest) (*tfprotov6.ValidateProviderConfigResponse, error) {
	resp, err := x.s.ValidateProviderConfig(ctx, req)
	if resp != nil {
		hide(resp.Diagnostics)
	}
	return resp, Error(err)
}

func (x served) ConfigureProvider(ctx context.Context, req *tfprotov6.ConfigureProviderRequest) (*tfprotov6.ConfigureProviderResponse, error) {
	resp, err := x.s.ConfigureProvider(ctx, req)
	if resp != nil {
		hide(resp.Diagnostics)
	}
	return resp, Error(err)
}

func (x served) StopProvider(ctx context.Context, req *tfprotov6.StopProviderRequest) (*tfprotov6.StopProviderResponse, error) {
	resp, err := x.s.StopProvider(ctx, req)
	if resp != nil {
		resp.Error = Hide(resp.Error)
	}
	return resp, Error(err)
}

func (x served) ValidateResourceConfig(ctx context.Context, req *tfprotov6.ValidateResourceConfigRequest) (*tfprotov6.ValidateResourceConfigResponse, error) {
	resp, err := x.s.ValidateResourceConfig(ctx, req)
	if resp != nil {
		hide(resp.Diagnostics)
	}
	return resp, Error(err)
}

func (x served) UpgradeResourceState(ctx context.Context, req *tfprotov6.UpgradeResourceStateRequest) (*tfprotov6.UpgradeResourceStateResponse, error) {
	resp, err := x.s.UpgradeResourceState(ctx, req)
	if resp != nil {
		hide(resp.Diagnostics)
	}
	return resp, Error(err)
}

func (x served) ReadResource(ctx context.Context, req *tfprotov6.ReadResourceRequest) (*tfprotov6.ReadResourceResponse, error) {
	resp, err := x.s.ReadResource(ctx, req)
	if resp != nil {
		hide(resp.Diagnostics)
	}
	return resp, Error(err)
}

func (x served) PlanResourceChange(ctx context.Context, req *tfprotov6.PlanResourceChangeRequest) (*tfprotov6.PlanResourceChangeResponse, error) {
	resp, err := x.s.PlanResourceChange(ctx, req)
	if resp != nil {
		hide(resp.Diagnostics)
	}
	return resp, Error(err)
}

func (x served) ApplyResourceChange(ctx context.Context, req *tfprotov6.ApplyResourceChangeRequest) (*tfprotov6.ApplyResourceChangeResponse, error) {
	resp, err := x.s.ApplyResourceChange(ctx, req)
	if resp != nil {
		hide(resp.Diagnostics)
	}
	return resp, Error(err)
}

func (x served) ImportResourceState(ctx context.Context, req *tfprotov6.ImportResourceStateRequest) (*tfprotov6.ImportResourceStateResponse, error) {
	resp, err := x.s.ImportResourceState(ctx, req)
	if resp != nil {
		hide(resp.Diagnostics)
	}
	return resp, Error(err)
}

func (x served) MoveResourceState(ctx context.Context, req *tfprotov6.MoveResourceStateRequest) (*tfprotov6.MoveResourceStateResponse, error) {
	resp, err := x.s.MoveResourceState(ctx, req)
	if resp != nil {
		hide(resp.Diagnostics)
	}
	return resp, Error(err)
}

func (x served) UpgradeResourceIdentity(ctx context.Context, req *tfprotov6.UpgradeResourceIdentityRequest) (*tfprotov6.UpgradeResourceIdentityResponse, error) {
	resp, err := x.s.UpgradeResourceIdentity(ctx, req)
	if resp != nil {
		hide(resp.Diagnostics)
	}
	return resp, Error(err)
}

func (x served) GenerateResourceConfig(ctx context.Context, req *tfprotov6.GenerateResourceConfigRequest) (*tfprotov6.GenerateResourceConfigResponse, error) {
	resp, err := x.s.GenerateResourceConfig(ctx, req)
	if resp != nil {
		hide(resp.Diagnostics)
	}
	return resp, Error(err)
}

func (x served) ValidateDataResourceConfig(ctx context.Context, req *tfprotov6.ValidateDataResourceConfigRequest) (*tfprotov6.ValidateDataResourceConfigResponse, error) {
	resp, err := x.s.ValidateDataResourceConfig(ctx, req)
	if resp != nil {
		hide(resp.Diagnostics)
	}
	return resp, Error(err)
}

func (x served) ReadDataSource(ctx context.Context, req *tfprotov6.ReadDataSourceRequest) (*tfprotov6.ReadDataSourceResponse, error) {
	resp, err := x.s.ReadDataSource(ctx, req)
	if resp != nil {
		hide(resp.Diagnostics)
	}
	return resp, Error(err)
}

func (x served) CallFunction(ctx context.Context, req *tfprotov6.CallFunctionRequest) (*tfprotov6.CallFunctionResponse, error) {
	resp, err := x.s.CallFunction(ctx, req)
	if resp != nil {
		if resp.Error != nil {
			resp.Error.Text = Hide(resp.Error.Text)
		}
	}
	return resp, Error(err)
}

func (x served) GetFunctions(ctx context.Context, req *tfprotov6.GetFunctionsRequest) (*tfprotov6.GetFunctionsResponse, error) {
	resp, err := x.s.GetFunctions(ctx, req)
	if resp != nil {
		hide(resp.Diagnostics)
	}
	return resp, Error(err)
}

func (x served) ValidateEphemeralResourceConfig(ctx context.Context, req *tfprotov6.ValidateEphemeralResourceConfigRequest) (*tfprotov6.ValidateEphemeralResourceConfigResponse, error) {
	resp, err := x.s.ValidateEphemeralResourceConfig(ctx, req)
	if resp != nil {
		hide(resp.Diagnostics)
	}
	return resp, Error(err)
}

func (x served) OpenEphemeralResource(ctx context.Context, req *tfprotov6.OpenEphemeralResourceRequest) (*tfprotov6.OpenEphemeralResourceResponse, error) {
	resp, err := x.s.OpenEphemeralResource(ctx, req)
	if resp != nil {
		hide(resp.Diagnostics)
	}
	return resp, Error(err)
}

func (x served) RenewEphemeralResource(ctx context.Context, req *tfprotov6.RenewEphemeralResourceRequest) (*tfprotov6.RenewEphemeralResourceResponse, error) {
	resp, err := x.s.RenewEphemeralResource(ctx, req)
	if resp != nil {
		hide(resp.Diagnostics)
	}
	return resp, Error(err)
}

func (x served) CloseEphemeralResource(ctx context.Context, req *tfprotov6.CloseEphemeralResourceRequest) (*tfprotov6.CloseEphemeralResourceResponse, error) {
	resp, err := x.s.CloseEphemeralResource(ctx, req)
	if resp != nil {
		hide(resp.Diagnostics)
	}
	return resp, Error(err)
}
