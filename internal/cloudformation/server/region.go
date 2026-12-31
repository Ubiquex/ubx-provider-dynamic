package server

import (
	"context"
	"fmt"
	"maps"

	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/ubiquex/ubx-provider-dynamic/internal/cloudformation"
	"github.com/ubiquex/ubx-provider-dynamic/internal/cloudformation/ccapi"
)

// Every resource has the region that it is in. It is the one of the stack if the
// user says none, and the state has it from the create on. So another setting later
// changes nothing for what is there.

// api is AWS in the region that a resource is in.
func (s *Server) api(region string) (*ccapi.Client, error) {
	v := s.Settings.Values()
	if region != "" {
		var err error
		if v, err = v.With("region", region); err != nil {
			return nil, fmt.Errorf("%s is %w", cloudformation.Region, err)
		}
	}
	rest, err := s.CCAPI.Rest.For(v)
	if err != nil {
		return nil, err
	}
	return &ccapi.Client{Rest: rest}, nil
}

// change is api for a request that makes, changes or deletes something. The login
// for it is there then, or nothing was sent. A plan needs none.
func (s *Server) change(ctx context.Context, region string) (*ccapi.Client, error) {
	api, err := s.api(region)
	if err == nil {
		err = api.Rest.Ready(ctx)
	}
	return api, err
}

// placed is a state with its region. One that has none is from before the state had
// it, or ubx looks for something that it doesn't know yet, and then it is the one of
// the stack. unknown is that a region that isn't known counts as none. In a plan it
// can also be one that another resource gives.
func (s *Server) placed(state tftypes.Value, unknown bool) (placed tftypes.Value, region string, err error) {
	m, is, err := regionIn(state)
	if err != nil {
		return state, "", err
	}
	if !is.IsKnown() && !unknown {
		return state, "", nil
	}
	if is.IsNull() || !is.IsKnown() {
		if region = s.Settings.Values().Get("region"); region == "" {
			return state, "", nil
		}
		m[cloudformation.Region] = tftypes.NewValue(tftypes.String, region)
		return tftypes.NewValue(state.Type(), m), region, nil
	}
	err = is.As(&region)
	return state, region, err
}

// stays are the two states of a change with the regions in them. A change that says
// none means the one where it is.
func (s *Server) stays(prior, planned tftypes.Value) (tftypes.Value, tftypes.Value, error) {
	prior, _, err := s.placed(prior, true)
	if err != nil {
		return prior, planned, err
	}
	_, was, err := regionIn(prior)
	if err != nil {
		return prior, planned, err
	}
	m, is, err := regionIn(planned)
	if err == nil && (is.IsNull() || !is.IsKnown()) {
		m[cloudformation.Region] = was
		planned = tftypes.NewValue(planned.Type(), m)
	}
	return prior, planned, err
}

func regionIn(state tftypes.Value) (map[string]tftypes.Value, tftypes.Value, error) {
	var m map[string]tftypes.Value
	if err := state.As(&m); err != nil {
		return nil, tftypes.Value{}, err
	}
	m = maps.Clone(m)
	return m, m[cloudformation.Region], nil
}
