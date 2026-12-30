// Package circle takes every resource type of a published snapshot through its
// whole life against a stand-in for its API: create, read, read again, change,
// read, delete, read. It says how far each type gets and why it stops.
//
// The provider under test is the real binary, started the way ubx starts it
// and spoken to over tfplugin. Nothing here fixes what it finds.
package circle

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"time"

	"github.com/hashicorp/go-hclog"
	"github.com/hashicorp/go-plugin"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	_ "github.com/hashicorp/terraform-plugin-go/tfprotov6/tf6server" // has the messages of tfplugin6
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/dynamicpb"
)

// attribute is what the circle needs of a schema.
type attribute struct {
	name     string
	typ      tftypes.Type
	required bool
	optional bool
	computed bool
	// in has the attributes of an object, or of the elements of a list or a map,
	// if the schema says more of them than their type.
	in []attribute
}

// schema is a resource type as the provider serves it.
type schema struct {
	attributes []attribute
	object     tftypes.Object
}

// provider is a running provider binary.
type provider struct {
	// patience is how long an apply can take, if it isn't 0. The provider itself
	// waits for hours. If a stand-in never says that something is done, one of
	// them has made a mistake.
	patience time.Duration
	client   *plugin.Client
	conn     *grpc.ClientConn
	schemas  map[string]schema
}

// connOnly gives the bare connection. tfplugin's own client is internal to
// terraform-plugin-go, and its messages can be had from the registry of
// protobuf without it.
type connOnly struct{ plugin.NetRPCUnsupportedPlugin }

func (connOnly) GRPCServer(*plugin.GRPCBroker, *grpc.Server) error {
	return errors.New("this is a client")
}

func (connOnly) GRPCClient(_ context.Context, _ *plugin.GRPCBroker, conn *grpc.ClientConn) (any, error) {
	return conn, nil
}

const mostBytes = 256 << 20 // as tf6server and ubx have it

// start runs the provider binary on a snapshot, with the two variables that
// ubx sets for it.
func start(binary, name, snapshot string) (*provider, error) {
	cmd := exec.Command(binary)
	cmd.Env = append(os.Environ(), "UBX_DYNAMIC_PROVIDER_NAME="+name, "UBX_SNAPSHOT_PATH="+snapshot)
	client := plugin.NewClient(&plugin.ClientConfig{
		HandshakeConfig: plugin.HandshakeConfig{
			ProtocolVersion:  6,
			MagicCookieKey:   "TF_PLUGIN_MAGIC_COOKIE",
			MagicCookieValue: "d602bf8f470bc67ca7faa0386276bbdd4330efaf76d1a219cb4d6991ca9872b2",
		},
		VersionedPlugins: map[int]plugin.PluginSet{6: {"provider": connOnly{}}},
		AllowedProtocols: []plugin.Protocol{plugin.ProtocolGRPC},
		Cmd:              cmd,
		Logger:           hclog.NewNullLogger(),
		StartTimeout:     startTimeout,
		GRPCDialOptions:  []grpc.DialOption{grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(mostBytes), grpc.MaxCallSendMsgSize(mostBytes))},
	})
	p := &provider{client: client}
	rpc, err := client.Client()
	if err != nil {
		client.Kill()
		return nil, fmt.Errorf("start the provider: %w", err)
	}
	raw, err := rpc.Dispense("provider")
	if err != nil {
		client.Kill()
		return nil, err
	}
	p.conn = raw.(*grpc.ClientConn)
	if err := p.readSchemas(); err != nil {
		client.Kill()
		return nil, err
	}
	return p, nil
}

func (p *provider) stop() { p.client.Kill() }

func message(name string) *dynamicpb.Message {
	d, err := protoregistry.GlobalFiles.FindDescriptorByName(protoreflect.FullName("tfplugin6." + name))
	if err != nil {
		panic(err)
	}
	return dynamicpb.NewMessage(d.(protoreflect.MessageDescriptor))
}

func field(m protoreflect.Message, name string) protoreflect.Value {
	return m.Get(m.Descriptor().Fields().ByName(protoreflect.Name(name)))
}

func set(m protoreflect.Message, name string, v any) {
	m.Set(m.Descriptor().Fields().ByName(protoreflect.Name(name)), protoreflect.ValueOf(v))
}

func (p *provider) call(ctx context.Context, name string, req *dynamicpb.Message) (protoreflect.Message, error) {
	resp := message(name + ".Response")
	if err := p.conn.Invoke(ctx, "/tfplugin6.Provider/"+name, req, resp); err != nil {
		return nil, err
	}
	diags := field(resp, "diagnostics").List()
	for i := range diags.Len() {
		if d := diags.Get(i).Message(); field(d, "severity").Enum() == 1 {
			return nil, fmt.Errorf("%s: %s", field(d, "summary").String(), field(d, "detail").String())
		}
	}
	return resp, nil
}

func (p *provider) readSchemas() error {
	resp, err := p.call(context.Background(), "GetProviderSchema", message("GetProviderSchema.Request"))
	if err != nil {
		return fmt.Errorf("read the schemas: %w", err)
	}
	p.schemas = map[string]schema{}
	field(resp, "resource_schemas").Map().Range(func(k protoreflect.MapKey, v protoreflect.Value) bool {
		var s schema
		s.attributes, err = attributes(field(field(v.Message(), "block").Message(), "attributes").List())
		if err != nil {
			err = fmt.Errorf("%s: %w", k.String(), err)
			return false
		}
		s.object = objectOf(s.attributes)
		p.schemas[k.String()] = s
		return true
	})
	return err
}

func attributes(l protoreflect.List) ([]attribute, error) {
	out := make([]attribute, 0, l.Len())
	for i := range l.Len() {
		m := l.Get(i).Message()
		a := attribute{name: field(m, "name").String(), required: field(m, "required").Bool(), optional: field(m, "optional").Bool(), computed: field(m, "computed").Bool()}
		if raw := field(m, "type").Bytes(); len(raw) > 0 {
			//nolint:staticcheck // the only way to read a type from the wire
			t, err := tftypes.ParseJSONType(raw)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", a.name, err)
			}
			a.typ = t
		} else {
			nested := field(m, "nested_type").Message()
			in, err := attributes(field(nested, "attributes").List())
			if err != nil {
				return nil, fmt.Errorf("%s: %w", a.name, err)
			}
			a.in = in
			switch obj := objectOf(in); field(nested, "nesting").Enum() {
			case 2:
				a.typ = tftypes.List{ElementType: obj}
			case 3:
				a.typ = tftypes.Set{ElementType: obj}
			case 4:
				a.typ = tftypes.Map{ElementType: obj}
			default:
				a.typ = obj
			}
		}
		out = append(out, a)
	}
	return out, nil
}

func objectOf(attrs []attribute) tftypes.Object {
	types := make(map[string]tftypes.Type, len(attrs))
	for _, a := range attrs {
		types[a.name] = a.typ
	}
	return tftypes.Object{AttributeTypes: types}
}

func setState(req protoreflect.Message, name string, t tftypes.Type, v tftypes.Value) error {
	dv, err := tfprotov6.NewDynamicValue(t, v)
	if err != nil {
		return fmt.Errorf("encode %s: %w", name, err)
	}
	m := message("DynamicValue")
	set(m, "msgpack", dv.MsgPack)
	set(req, name, protoreflect.Message(m))
	return nil
}

func stateIn(resp protoreflect.Message, name string, t tftypes.Type) (tftypes.Value, error) {
	m := field(resp, name).Message()
	dv := tfprotov6.DynamicValue{MsgPack: field(m, "msgpack").Bytes()}
	if len(dv.MsgPack) == 0 {
		return tftypes.NewValue(t, nil), nil
	}
	return dv.Unmarshal(t)
}

func (p *provider) request(rpc, typeName string, states map[string]tftypes.Value) (*dynamicpb.Message, error) {
	req := message(rpc + ".Request")
	set(req, "type_name", typeName)
	for name, v := range states {
		if err := setState(req, name, p.schemas[typeName].object, v); err != nil {
			return nil, err
		}
	}
	return req, nil
}

func (p *provider) read(ctx context.Context, typeName string, current tftypes.Value) (tftypes.Value, error) {
	req, err := p.request("ReadResource", typeName, map[string]tftypes.Value{"current_state": current})
	if err != nil {
		return tftypes.Value{}, err
	}
	resp, err := p.call(ctx, "ReadResource", req)
	if err != nil {
		return tftypes.Value{}, err
	}
	return stateIn(resp, "new_state", p.schemas[typeName].object)
}

// apply is a create, a change or a delete, with the planned state as the
// config, which is how ubx sends it. ubx asks for a plan only before a delete.
func (p *provider) apply(ctx context.Context, typeName string, prior, planned tftypes.Value) (tftypes.Value, error) {
	if p.patience > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, p.patience)
		defer cancel()
	}
	var private []byte
	if planned.IsNull() {
		req, err := p.request("PlanResourceChange", typeName, map[string]tftypes.Value{"prior_state": prior, "proposed_new_state": planned, "config": planned})
		if err != nil {
			return tftypes.Value{}, err
		}
		resp, err := p.call(ctx, "PlanResourceChange", req)
		if err != nil {
			return tftypes.Value{}, err
		}
		private = field(resp, "planned_private").Bytes()
	}
	req, err := p.request("ApplyResourceChange", typeName, map[string]tftypes.Value{"prior_state": prior, "planned_state": planned, "config": planned})
	if err != nil {
		return tftypes.Value{}, err
	}
	set(req, "planned_private", private)
	resp, err := p.call(ctx, "ApplyResourceChange", req)
	if err != nil {
		return tftypes.Value{}, err
	}
	return stateIn(resp, "new_state", p.schemas[typeName].object)
}

// replaces is how many attributes a plan says can't change without a destroy and
// a create.
func (p *provider) replaces(ctx context.Context, typeName string, prior, planned tftypes.Value) (int, error) {
	req, err := p.request("PlanResourceChange", typeName, map[string]tftypes.Value{"prior_state": prior, "proposed_new_state": planned, "config": planned})
	if err != nil {
		return 0, err
	}
	resp, err := p.call(ctx, "PlanResourceChange", req)
	if err != nil {
		return 0, err
	}
	return field(resp, "requires_replace").List().Len(), nil
}
