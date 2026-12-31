package mixedserver_test

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	cfnserver "github.com/ubiquex/ubx-provider-dynamic/internal/cloudformation/server"
	"github.com/ubiquex/ubx-provider-dynamic/internal/dynserver"
	"github.com/ubiquex/ubx-provider-dynamic/internal/mixedserver"
	"github.com/ubiquex/ubx-provider-dynamic/internal/settings"
	smithyserver "github.com/ubiquex/ubx-provider-dynamic/internal/smithy/server"
)

// Each of the four servers declares the settings of its provider, takes them and
// refuses a wrong one.
func TestEveryServerTakesSettings(t *testing.T) {
	chosen := map[string]*settings.Chosen{}
	of := func(name string) *settings.Chosen {
		chosen[name] = new(settings.Chosen)
		return chosen[name]
	}
	cfn := cfnserver.New("aws", nil, nil)
	cfn.Settings = of("cloudformation")
	servers := map[string]tfprotov6.ProviderServer{
		"cloudformation": cfn,
		"dynserver":      &dynserver.Server{ProviderName: "aws", Settings: of("dynserver")},
		"smithy":         &smithyserver.Server{ProviderName: "aws", Settings: of("smithy")},
		"mixed":          &mixedserver.Server{ProviderName: "aws", Settings: of("mixed")},
	}
	typ := settings.Schema("aws").ValueType()
	say := func(region any) *tfprotov6.DynamicValue {
		v, err := tfprotov6.NewDynamicValue(typ, tftypes.NewValue(typ, map[string]tftypes.Value{
			"region": tftypes.NewValue(tftypes.String, region), "account_id": tftypes.NewValue(tftypes.String, nil),
		}))
		if err != nil {
			t.Fatal(err)
		}
		return &v
	}
	ctx := context.Background()
	for name, s := range servers {
		schema, err := s.GetProviderSchema(ctx, &tfprotov6.GetProviderSchemaRequest{})
		if err != nil || !schema.Provider.ValueType().Equal(typ) {
			t.Errorf("%s: its schema is %v, %v", name, schema.Provider.ValueType(), err)
		}
		for region, good := range map[any]bool{"eu-west-1": true, "Ireland": false, nil: false} {
			v, err := s.ValidateProviderConfig(ctx, &tfprotov6.ValidateProviderConfigRequest{Config: say(region)})
			if err != nil || (len(v.Diagnostics) == 0) != good {
				t.Errorf("%s: %v is checked with %v, %v", name, region, v.Diagnostics, err)
			}
			c, err := s.ConfigureProvider(ctx, &tfprotov6.ConfigureProviderRequest{Config: say(region)})
			if err != nil || (len(c.Diagnostics) == 0) != good {
				t.Errorf("%s: %v is answered with %v, %v", name, region, c.Diagnostics, err)
			}
		}
		if got := chosen[name].Values().Get("region"); got != "eu-west-1" {
			t.Errorf("%s has the region %q", name, got)
		}
	}
}
