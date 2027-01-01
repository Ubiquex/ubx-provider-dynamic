package dynserver

import (
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/ubiquex/ubx-provider-dynamic/internal/names"
	"github.com/ubiquex/ubx-provider-dynamic/internal/wire"
)

// valueFromResponse decodes a real REST API response body (already JSON-
// decoded by restexec.Client.Do) into the resource's own object type. A
// nil body (a 204, or any real empty success response) is treated as an
// error here specifically -- Create/Read/Update all need the API's own
// object representation back to build NewState; a provider whose create
// endpoint returns 201 with no body is real but not one either GitHub's or
// Datadog's own resources this ticket validates against do.
//
// had is what the state had, or what was sent, by the names of the attributes.
// It is where the values come from that the API never shows.
func valueFromResponse(body any, rt *ResourceType, had map[string]any) (tftypes.Value, error) {
	if body == nil {
		return tftypes.Value{}, fmt.Errorf("API response had no body -- cannot build resource state without it")
	}
	shown := names.ToAttributes(body, rt.Names)
	rt.withoutApplied(shown)
	return wire.FromJSON(names.KeepHidden(shown, had, rt.Names), rt.ObjectType)
}

// splitImportID parses ImportResourceState's own "owner/repo"-shaped ID
// convention -- see Server.ImportResourceState's own doc comment for why.
func splitImportID(id string, params []string) (map[string]string, error) {
	if len(params) == 0 {
		return map[string]string{}, nil
	}
	parts := strings.Split(id, "/")
	if len(parts) != len(params) {
		return nil, fmt.Errorf("expected an import ID shaped as %q (%d parts separated by \"/\"), got %q (%d parts)",
			strings.Join(params, "/"), len(params), id, len(parts))
	}
	out := make(map[string]string, len(params))
	for i, p := range params {
		out[p] = parts[i]
	}
	return out, nil
}
