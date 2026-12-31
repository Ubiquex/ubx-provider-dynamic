// Package settings has what each provider wants to know from a stack before it
// can work, and takes what a stack says.
//
// A setting is in the provider's own schema, and ConfigureProvider takes it. The
// engine knows no provider by name, so it shows what is written here (ADR 0025).
package settings

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// Setting is one of them.
type Setting struct {
	Name string
	// Description says what it is and where a person finds the value.
	Description string
	// Required is that a stack has to say it.
	Required bool
	// Stays is that it can't become another one while a stack has resources of
	// the provider, because they wouldn't be found any more.
	Stays bool
	// read checks what a stack says, and writes it in the one way that is used.
	read func(string) (string, error)
}

// Of are the settings of a provider, by its published name. One that isn't in the
// list has none.
func Of(provider string) []Setting { return providers[provider].settings }

// Stay are the names of the settings that stay.
func Stay(provider string) []string {
	out := []string{}
	for _, s := range Of(provider) {
		if s.Stays {
			out = append(out, s.Name)
		}
	}
	return out
}

// Schema is the schema of the provider itself.
func Schema(provider string) *tfprotov6.Schema {
	block := &tfprotov6.SchemaBlock{}
	for _, s := range Of(provider) {
		block.Attributes = append(block.Attributes, &tfprotov6.SchemaAttribute{
			Name: s.Name, Type: tftypes.String, Description: s.Description, Required: s.Required, Optional: !s.Required,
		})
	}
	return &tfprotov6.Schema{Version: 1, Block: block}
}

// Values are what a stack says, checked. The zero value is a stack that says
// nothing.
type Values struct {
	provider string
	said     map[string]string
}

// Take reads the config of a ConfigureProvider. The error names everything that
// is wrong in it.
func Take(provider string, config *tfprotov6.DynamicValue) (Values, error) {
	v := Values{provider: provider, said: map[string]string{}}
	var said map[string]tftypes.Value
	if config != nil && len(config.MsgPack)+len(config.JSON) > 0 {
		is, err := config.Unmarshal(Schema(provider).ValueType())
		if err == nil && !is.IsNull() {
			err = is.As(&said)
		}
		if err != nil {
			return v, fmt.Errorf("the settings can't be read: %w", err)
		}
	}
	var wrong []error
	for _, s := range Of(provider) {
		var text string
		switch is := said[s.Name]; {
		case said == nil || is.IsNull():
			if s.Required {
				wrong = append(wrong, fmt.Errorf("the setting %s is missing. %s", s.Name, s.Description))
			}
			continue
		case !is.IsKnown():
			wrong = append(wrong, fmt.Errorf("the setting %s isn't known yet, and it has to be before anything is planned", s.Name))
			continue
		default:
			if err := is.As(&text); err != nil {
				wrong = append(wrong, fmt.Errorf("the setting %s: %w", s.Name, err))
				continue
			}
		}
		text, err := s.read(text)
		if err != nil {
			wrong = append(wrong, fmt.Errorf("the setting %s can't be %w. %s", s.Name, err, s.Description))
			continue
		}
		v.said[s.Name] = text
	}
	return v, errors.Join(wrong...)
}

// Get is what a stack says for one, or "".
func (v Values) Get(name string) string { return v.said[name] }

// With is the same with another value for one of them, which a resource says for
// itself.
func (v Values) With(name, value string) (Values, error) {
	for _, s := range Of(v.provider) {
		if s.Name != name {
			continue
		}
		text, err := s.read(value)
		if err != nil {
			return v, err
		}
		if v.said = maps.Clone(v.said); v.said == nil {
			v.said = map[string]string{}
		}
		v.said[name] = text
		return v, nil
	}
	return v, fmt.Errorf("%s has no setting %s", v.provider, name)
}

// Fill puts what a stack says into a text with {names} in it, as an address has
// them.
func (v Values) Fill(template string) (string, error) {
	return replace(template, func(part string) (string, error) {
		if f := providers[v.provider].parts[part].is; f != nil {
			if is := f(v); is != "" {
				return is, nil
			}
		} else if is := v.said[part]; is != "" {
			return is, nil
		}
		return "", fmt.Errorf("the setting %s of the provider isn't set, and the address %s is made from it", cmp.Or(providers[v.provider].parts[part].from, part), template)
	})
}

// Named are the addresses that a stack names whole, like the one of a cluster. The
// provider can send there, though its manifest can't declare them.
func (v Values) Named() []string {
	var out []string
	for _, part := range providers[v.provider].parts {
		if part.whole && v.said[part.from] != "" {
			out = append(out, part.is(v))
		}
	}
	return out
}

// replace gives each {part} of a text what f says for it.
func replace(text string, f func(part string) (string, error)) (string, error) {
	var out strings.Builder
	for {
		before, rest, ok := strings.Cut(text, "{")
		part, after, closed := strings.Cut(rest, "}")
		if out.WriteString(before); !ok {
			return out.String(), nil
		}
		if !closed {
			return "", fmt.Errorf("%q has a { without a }", text)
		}
		is, err := f(part)
		if err != nil {
			return "", err
		}
		out.WriteString(is)
		text = after
	}
}

// Chosen has the values that a running provider was given. Its servers and their
// types share one, and nil is one that nobody can give any.
type Chosen struct {
	provider string
	values   atomic.Pointer[Values]
}

// New is for a provider that wasn't given any yet.
func New(provider string) *Chosen { return &Chosen{provider: provider} }

// Values are the ones of the last ConfigureProvider, or none.
func (c *Chosen) Values() Values {
	if c == nil {
		return Values{}
	}
	if v := c.values.Load(); v != nil {
		return *v
	}
	return Values{provider: c.provider}
}

// Configure is the answer to a ConfigureProvider.
func (c *Chosen) Configure(provider string, req *tfprotov6.ConfigureProviderRequest) (*tfprotov6.ConfigureProviderResponse, error) {
	v, err := Take(provider, req.Config)
	if err != nil {
		return &tfprotov6.ConfigureProviderResponse{Diagnostics: refusal(provider, err)}, nil
	}
	if c != nil {
		c.values.Store(&v)
	}
	return &tfprotov6.ConfigureProviderResponse{}, nil
}

// Validate is the answer to a ValidateProviderConfig.
func Validate(provider string, req *tfprotov6.ValidateProviderConfigRequest) (*tfprotov6.ValidateProviderConfigResponse, error) {
	out := &tfprotov6.ValidateProviderConfigResponse{PreparedConfig: req.Config}
	if _, err := Take(provider, req.Config); err != nil {
		out.Diagnostics = refusal(provider, err)
	}
	return out, nil
}

func refusal(provider string, err error) []*tfprotov6.Diagnostic {
	return []*tfprotov6.Diagnostic{{Severity: tfprotov6.DiagnosticSeverityError, Summary: "the settings of " + provider, Detail: err.Error()}}
}

// Providers are the ones that have settings.
func Providers() []string { return slices.Sorted(maps.Keys(providers)) }
