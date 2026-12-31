package restexec

import (
	"fmt"
	"net/url"

	"github.com/ubiquex/ubx-provider-dynamic/internal/hosts"
	"github.com/ubiquex/ubx-provider-dynamic/internal/settings"
)

// Placed is an Authenticator that asks somebody for its login, or whose login
// depends on where the API is.
type Placed interface {
	For(settings.Values, *hosts.Allowed) Authenticator
}

// For is c for what a stack says. The settings are put into its address, the login
// is for the same place, and it can send to a host that one of them names. An
// error is that nothing can be sent.
func (c *Client) For(v settings.Values) (*Client, error) {
	out := *c
	var err error
	if out.BaseURL, err = v.Fill(c.BaseURL); err != nil {
		return nil, fmt.Errorf("%w. Nothing was sent", err)
	}
	if out.Hosts, err = c.Hosts.With(v.Named()...); err != nil {
		return nil, fmt.Errorf("%w. Nothing was sent", err)
	}
	// Every request is checked again when it leaves. Here a change can still say that
	// nothing was sent.
	at, err := url.Parse(out.BaseURL)
	if err == nil {
		err = out.Hosts.Check(at)
	}
	if err != nil {
		return nil, err
	}
	if a, ok := c.Authenticator.(Placed); ok {
		out.Authenticator = a.For(v, out.Hosts)
	}
	return &out, nil
}
