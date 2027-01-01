// Package absent answers for what ubx's own providers don't have.
package absent

import (
	"context"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
)

// DataSources is for a server to embed. tfplugin6 has two calls for data sources,
// and nobody makes them, because no schema names one (ADR 0026).
type DataSources struct{}

func none() []*tfprotov6.Diagnostic {
	return []*tfprotov6.Diagnostic{{Severity: tfprotov6.DiagnosticSeverityError, Summary: "not supported", Detail: "ubx's own providers have no data sources yet"}}
}

func (DataSources) ValidateDataResourceConfig(context.Context, *tfprotov6.ValidateDataResourceConfigRequest) (*tfprotov6.ValidateDataResourceConfigResponse, error) {
	return &tfprotov6.ValidateDataResourceConfigResponse{Diagnostics: none()}, nil
}

func (DataSources) ReadDataSource(context.Context, *tfprotov6.ReadDataSourceRequest) (*tfprotov6.ReadDataSourceResponse, error) {
	return &tfprotov6.ReadDataSourceResponse{Diagnostics: none()}, nil
}
