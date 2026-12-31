package secret

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
)

func TestHide(t *testing.T) {
	Know("short", "a-long-one", "a-long-one-and-more", " with-a-line\n", `a"b/c+d e&f`)
	for text, want := range map[string]string{
		"short stays": "short stays",
		"a-long-one, a-long-one-and-more, with-a-line": Hidden + ", " + Hidden + ", " + Hidden,
		`{"a": "a\"b/c+d e\u0026f"}`:                   `{"a": "` + Hidden + `"}`,
		`?q=a%22b%2Fc%2Bd+e%26f&r=1`:                   "?q=" + Hidden + "&r=1",
		"YS1sb25nLW9uZQ== and the rest":                Hidden + "== and the rest",
	} {
		if got := Hide(text); got != want {
			t.Errorf("%s is %s and not %s", text, got, want)
		}
	}
	plain := errors.New("nothing")
	if Error(plain) != plain || Error(nil) != nil {
		t.Error("another error")
	}
}

// Every method of a server hides what is known, in whatever it says that isn't a
// value: the inner server says it in each text that it can find.
func TestServe(t *testing.T) {
	const s = "hush-in-an-answer"
	Know(s)
	methods := reflect.TypeFor[tfprotov6.ProviderServer]()
	outer := reflect.ValueOf(Serve(loud{}))
	if methods.NumMethod() < 20 {
		t.Fatal("it has no methods")
	}
	for i := range methods.NumMethod() {
		m := methods.Method(i)
		out := outer.MethodByName(m.Name).Call([]reflect.Value{reflect.ValueOf(context.Background()), reflect.New(m.Type.In(1).Elem())})
		if text := out[1].Interface().(error).Error(); text != "an error with "+Hidden {
			t.Errorf("the error of %s is %s", m.Name, text)
		}
		n := 0
		var look func(v reflect.Value)
		look = func(v reflect.Value) {
			switch v.Kind() {
			case reflect.Pointer:
				if !v.IsNil() {
					look(v.Elem())
				}
			case reflect.Struct:
				for i := range v.NumField() {
					look(v.Field(i))
				}
			case reflect.Slice:
				for i := range v.Len() {
					look(v.Index(i))
				}
			case reflect.String:
				if strings.Contains(v.String(), s) {
					t.Errorf("%s says %s", m.Name, v.String())
				}
				if strings.Contains(v.String(), Hidden) {
					n++
				}
			}
		}
		look(out[0])
		if n == 0 {
			t.Errorf("%s says nothing, so nothing is tested", m.Name)
		}
	}
}

func say[T any]() (*T, error) {
	out := new(T)
	v := reflect.ValueOf(out).Elem()
	const s = "hush-in-an-answer"
	if f := v.FieldByName("Diagnostics"); f.IsValid() {
		f.Set(reflect.ValueOf([]*tfprotov6.Diagnostic{nil, {Summary: "a " + s, Detail: "b " + s}}))
	} else if f := v.FieldByName("Error"); f.Kind() == reflect.String {
		f.SetString(s)
	} else {
		f.Set(reflect.ValueOf(&tfprotov6.FunctionError{Text: s}))
	}
	return out, errors.New("an error with " + s)
}

type loud struct{}

func (loud) GetMetadata(context.Context, *tfprotov6.GetMetadataRequest) (*tfprotov6.GetMetadataResponse, error) {
	return say[tfprotov6.GetMetadataResponse]()
}

func (loud) GetProviderSchema(context.Context, *tfprotov6.GetProviderSchemaRequest) (*tfprotov6.GetProviderSchemaResponse, error) {
	return say[tfprotov6.GetProviderSchemaResponse]()
}

func (loud) GetResourceIdentitySchemas(context.Context, *tfprotov6.GetResourceIdentitySchemasRequest) (*tfprotov6.GetResourceIdentitySchemasResponse, error) {
	return say[tfprotov6.GetResourceIdentitySchemasResponse]()
}

func (loud) ValidateProviderConfig(context.Context, *tfprotov6.ValidateProviderConfigRequest) (*tfprotov6.ValidateProviderConfigResponse, error) {
	return say[tfprotov6.ValidateProviderConfigResponse]()
}

func (loud) ConfigureProvider(context.Context, *tfprotov6.ConfigureProviderRequest) (*tfprotov6.ConfigureProviderResponse, error) {
	return say[tfprotov6.ConfigureProviderResponse]()
}

func (loud) StopProvider(context.Context, *tfprotov6.StopProviderRequest) (*tfprotov6.StopProviderResponse, error) {
	return say[tfprotov6.StopProviderResponse]()
}

func (loud) ValidateResourceConfig(context.Context, *tfprotov6.ValidateResourceConfigRequest) (*tfprotov6.ValidateResourceConfigResponse, error) {
	return say[tfprotov6.ValidateResourceConfigResponse]()
}

func (loud) UpgradeResourceState(context.Context, *tfprotov6.UpgradeResourceStateRequest) (*tfprotov6.UpgradeResourceStateResponse, error) {
	return say[tfprotov6.UpgradeResourceStateResponse]()
}

func (loud) ReadResource(context.Context, *tfprotov6.ReadResourceRequest) (*tfprotov6.ReadResourceResponse, error) {
	return say[tfprotov6.ReadResourceResponse]()
}

func (loud) PlanResourceChange(context.Context, *tfprotov6.PlanResourceChangeRequest) (*tfprotov6.PlanResourceChangeResponse, error) {
	return say[tfprotov6.PlanResourceChangeResponse]()
}

func (loud) ApplyResourceChange(context.Context, *tfprotov6.ApplyResourceChangeRequest) (*tfprotov6.ApplyResourceChangeResponse, error) {
	return say[tfprotov6.ApplyResourceChangeResponse]()
}

func (loud) ImportResourceState(context.Context, *tfprotov6.ImportResourceStateRequest) (*tfprotov6.ImportResourceStateResponse, error) {
	return say[tfprotov6.ImportResourceStateResponse]()
}

func (loud) MoveResourceState(context.Context, *tfprotov6.MoveResourceStateRequest) (*tfprotov6.MoveResourceStateResponse, error) {
	return say[tfprotov6.MoveResourceStateResponse]()
}

func (loud) UpgradeResourceIdentity(context.Context, *tfprotov6.UpgradeResourceIdentityRequest) (*tfprotov6.UpgradeResourceIdentityResponse, error) {
	return say[tfprotov6.UpgradeResourceIdentityResponse]()
}

func (loud) GenerateResourceConfig(context.Context, *tfprotov6.GenerateResourceConfigRequest) (*tfprotov6.GenerateResourceConfigResponse, error) {
	return say[tfprotov6.GenerateResourceConfigResponse]()
}

func (loud) ValidateDataResourceConfig(context.Context, *tfprotov6.ValidateDataResourceConfigRequest) (*tfprotov6.ValidateDataResourceConfigResponse, error) {
	return say[tfprotov6.ValidateDataResourceConfigResponse]()
}

func (loud) ReadDataSource(context.Context, *tfprotov6.ReadDataSourceRequest) (*tfprotov6.ReadDataSourceResponse, error) {
	return say[tfprotov6.ReadDataSourceResponse]()
}

func (loud) CallFunction(context.Context, *tfprotov6.CallFunctionRequest) (*tfprotov6.CallFunctionResponse, error) {
	return say[tfprotov6.CallFunctionResponse]()
}

func (loud) GetFunctions(context.Context, *tfprotov6.GetFunctionsRequest) (*tfprotov6.GetFunctionsResponse, error) {
	return say[tfprotov6.GetFunctionsResponse]()
}

func (loud) ValidateEphemeralResourceConfig(context.Context, *tfprotov6.ValidateEphemeralResourceConfigRequest) (*tfprotov6.ValidateEphemeralResourceConfigResponse, error) {
	return say[tfprotov6.ValidateEphemeralResourceConfigResponse]()
}

func (loud) OpenEphemeralResource(context.Context, *tfprotov6.OpenEphemeralResourceRequest) (*tfprotov6.OpenEphemeralResourceResponse, error) {
	return say[tfprotov6.OpenEphemeralResourceResponse]()
}

func (loud) RenewEphemeralResource(context.Context, *tfprotov6.RenewEphemeralResourceRequest) (*tfprotov6.RenewEphemeralResourceResponse, error) {
	return say[tfprotov6.RenewEphemeralResourceResponse]()
}

func (loud) CloseEphemeralResource(context.Context, *tfprotov6.CloseEphemeralResourceRequest) (*tfprotov6.CloseEphemeralResourceResponse, error) {
	return say[tfprotov6.CloseEphemeralResourceResponse]()
}
