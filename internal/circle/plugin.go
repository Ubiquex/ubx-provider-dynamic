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
	"strings"
	"sync"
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

	"github.com/ubiquex/ubx-provider-dynamic/internal/standin"
	"github.com/ubiquex/ubx-provider-dynamic/internal/unsent"
)

// attribute is what the circle needs of a schema.
type attribute struct {
	name     string
	typ      tftypes.Type
	required bool
	optional bool
	computed bool
	// sensitive is that the value is a secret, with everything in it.
	sensitive bool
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
	settings []attribute // of the provider itself
	// log is what the API of a type was asked, and broken has the answers of
	// ApplyResourceChange that say something else about it.
	log    func(typeName string) []standin.Exchange
	mu     sync.Mutex
	broken []string
	// refused is how many changes were refused with nothing sent, by the API, and
	// before the API was asked for a change because of what it is in.
	refused [3]int
}

// refusal is an answer with an error in it. An error without an answer is another
// one, and nobody knows then what happened.
type refusal struct {
	text   string
	unsent bool // it has the mark for "nothing was sent"
}

func (r *refusal) Error() string { return r.text }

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
// ubx sets for it, and gives it the settings of a stack.
func start(binary, name, snapshot string, said map[string]string) (*provider, error) {
	cmd := exec.Command(binary)
	cmd.Env = append(os.Environ(), "UBX_DYNAMIC_PROVIDER_NAME="+name, "UBX_SNAPSHOT_PATH="+snapshot)
	return launch(cmd, said)
}

// launch starts a provider with the environment that cmd has and no other, and
// gives it the settings of a stack. go-plugin wants to have the stderr of cmd itself.
func launch(cmd *exec.Cmd, said map[string]string) (*provider, error) {
	stderr := cmd.Stderr
	cmd.Stderr = nil
	client := plugin.NewClient(&plugin.ClientConfig{
		HandshakeConfig: plugin.HandshakeConfig{
			ProtocolVersion:  6,
			MagicCookieKey:   "TF_PLUGIN_MAGIC_COOKIE",
			MagicCookieValue: "d602bf8f470bc67ca7faa0386276bbdd4330efaf76d1a219cb4d6991ca9872b2",
		},
		VersionedPlugins: map[int]plugin.PluginSet{6: {"provider": connOnly{}}},
		AllowedProtocols: []plugin.Protocol{plugin.ProtocolGRPC},
		Cmd:              cmd,
		Stderr:           stderr,
		SkipHostEnv:      true,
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
	err = p.readSchemas()
	if err == nil {
		err = p.configure(said)
	}
	if err != nil {
		client.Kill()
		return nil, err
	}
	return p, nil
}

// configure gives the provider settings. ubx sends every one that the schema has,
// and null for those that nobody said.
func (p *provider) configure(said map[string]string) error {
	t := objectOf(p.settings)
	all := map[string]tftypes.Value{}
	for name, typ := range t.AttributeTypes {
		all[name] = tftypes.NewValue(typ, nil)
	}
	for name, v := range said {
		if all[name] = tftypes.NewValue(tftypes.String, v); t.AttributeTypes[name] == nil {
			return fmt.Errorf("the provider has no setting %s", name)
		}
	}
	req := message("ConfigureProvider.Request")
	set(req, "terraform_version", "circle")
	if err := setState(req, "config", t, tftypes.NewValue(t, all)); err != nil {
		return err
	}
	_, err := p.call(context.Background(), "ConfigureProvider", req)
	return err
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
	// Private is where an ApplyResourceChange says that nothing was sent.
	var private string
	if f := resp.Descriptor().Fields().ByName("private"); f != nil && name == "ApplyResourceChange" {
		private = string(resp.Get(f).Bytes())
	}
	diags := field(resp, "diagnostics").List()
	for i := range diags.Len() {
		if d := diags.Get(i).Message(); field(d, "severity").Enum() == 1 {
			text := fmt.Sprintf("%s: %s", field(d, "summary").String(), field(d, "detail").String())
			if private != "" && private != unsent.Mark {
				return nil, fmt.Errorf("Private has %q in it: %s", private, text)
			}
			return nil, &refusal{text, private != ""}
		}
	}
	if private != "" {
		return nil, fmt.Errorf("this went well, and Private has %q in it", private)
	}
	return resp, nil
}

func (p *provider) readSchemas() error {
	resp, err := p.call(context.Background(), "GetProviderSchema", message("GetProviderSchema.Request"))
	if err != nil {
		return fmt.Errorf("read the schemas: %w", err)
	}
	if p.settings, err = attributes(field(field(field(resp, "provider").Message(), "block").Message(), "attributes").List()); err != nil {
		return err
	}
	if n := field(resp, "data_source_schemas").Map().Len(); n > 0 {
		return fmt.Errorf("the schema names %d data sources, and there are none", n)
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
		a := attribute{name: field(m, "name").String(), required: field(m, "required").Bool(), optional: field(m, "optional").Bool(), computed: field(m, "computed").Bool(), sensitive: field(m, "sensitive").Bool()}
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
	return p.send(ctx, typeName, req, private)
}

// send is one ApplyResourceChange, and compares what its answer says about the
// requests with those that the API got.
func (p *provider) send(ctx context.Context, typeName string, req *dynamicpb.Message, private []byte) (tftypes.Value, error) {
	set(req, "planned_private", private)
	had := len(p.log(typeName))
	resp, err := p.call(ctx, "ApplyResourceChange", req)
	wrong := saysOfSent(err, p.log(typeName)[had:])
	p.mu.Lock()
	if says := new(refusal); wrong != "" {
		p.broken = append(p.broken, typeName+": "+wrong)
	} else if errors.As(err, &says) {
		switch {
		case says.unsent:
			p.refused[0]++
		case strings.Contains(says.text, notThere):
			p.refused[2]++
		default:
			p.refused[1]++
		}
	}
	p.mu.Unlock()
	if err != nil {
		return tftypes.Value{}, err
	}
	return stateIn(resp, "new_state", p.schemas[typeName].object)
}

// saysOfSent is what is wrong with the mark for "nothing was sent" in the answer
// to a change, or its absence. sent is what the API got.
func saysOfSent(err error, sent []standin.Exchange) string {
	var write *standin.Exchange
	for i := range sent {
		if sent[i].Writes() {
			write = &sent[i]
		}
	}
	var says *refusal
	switch {
	case !errors.As(err, &says) && err != nil && strings.Contains(err.Error(), "Private has"):
		return err.Error()
	case says == nil:
		return "" // it went well, or nobody knows how it went
	case says.unsent && write != nil:
		return fmt.Sprintf("it says that nothing was sent, and the API got %s. %s", write, says)
	case !says.unsent && write == nil && !strings.Contains(says.text, notThere):
		return "it doesn't say that nothing was sent, and the API got nothing that changes something. " + says.text
	case says.unsent && strings.Contains(says.text, notThere):
		return "ubx doesn't try it again, and what it is in can be there in a moment. " + says.text
	}
	return ""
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
