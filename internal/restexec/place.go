package restexec

import (
	"fmt"

	"github.com/ubiquex/ubx-provider-dynamic/internal/settings"
)

// Placed is an Authenticator whose login depends on where the API is.
type Placed interface {
	For(settings.Values) Authenticator
}

// For is c for what a stack says. The settings are put into its address, and the
// login is for the same place. An error is that nothing can be sent.
func (c *Client) For(v settings.Values) (*Client, error) {
	out := *c
	var err error
	if out.BaseURL, err = v.Fill(c.BaseURL); err != nil {
		return nil, fmt.Errorf("%w. Nothing was sent", err)
	}
	if a, ok := c.Authenticator.(Placed); ok {
		out.Authenticator = a.For(v)
	}
	return &out, nil
}
