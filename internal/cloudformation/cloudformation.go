// Package cloudformation translates AWS's real, published CloudFormation
// resource-provider schema registry (schema.cloudformation.<region>.amazonaws.com,
// one real JSON Schema-shaped file per real "AWS::<Namespace>::<Type>"
// resource type) into the same real *tfprotov6.Schema shape
// internal/schema.Translator already produces for OpenAPI/Discovery
// Documents -- schema-layer reuse, not a fourth, parallel translator.
//
// CFN's own real schema dialect is close enough to OpenAPI's schema
// object (type/properties/items/$ref/oneOf/anyOf/allOf/enum/description)
// that this package converts each real CFN resource schema into a real,
// already-resolved *openapi3.Schema tree and hands it straight to
// Translator's existing BuildTopLevel, mirroring internal/discoverydoc's
// own identical real precedent (see that package's own doc comment).
//
// Real, confirmed structural difference from every other real source
// this provider already reads, found directly against the real, live
// registry (not assumed): a CFN schema is EXPLICITLY resource-shaped --
// there is no separate create-request/read-response pair to merge the
// way OpenAPI/Discovery-Document sources need (resourcemap.go's own real
// "response-schema-identity" heuristic, or Discovery's own explicit
// method-name convention). One schema, one resource, its own top-level
// "properties" IS both the writable request shape and the readable
// response shape at once -- readOnlyProperties/createOnlyProperties/
// primaryIdentifier are real, separate JSON-Pointer lists layered on top
// of that single properties tree, not a second schema.
package cloudformation

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	uschema "github.com/ubiquex/ubx-provider-dynamic/internal/schema"
)

// rawSchema is one real CFN JSON-Schema-shaped node -- the real,
// confirmed vocabulary the live registry actually uses (checked directly
// against the real, downloaded registry during the AWS coverage
// investigation this same session's own arc already did, not assumed):
// type/properties/items/$ref/oneOf/anyOf/allOf/enum/description/required,
// resolved either inline or against the resource's own top-level
// "definitions" map (CFN's real local-$ref convention, "#/definitions/X",
// confirmed live against AWS::CloudFront::Function's own real
// FunctionConfig nesting).
type rawSchema struct {
	Type        flexType              `json:"type"`
	Description string                `json:"description"`
	Ref         string                `json:"$ref"`
	Properties  map[string]*rawSchema `json:"properties"`
	Items       *rawSchema            `json:"items"`
	Enum        []any                 `json:"enum"`
	Required    []string              `json:"required"`
	OneOf       []*rawSchema          `json:"oneOf"`
	AnyOf       []*rawSchema          `json:"anyOf"`
	AllOf       []*rawSchema          `json:"allOf"`

	// These two say which other properties an object takes: false, or a schema
	// for them, and a schema by a pattern for the name. The first is false in
	// hundreds of maps that have the second, so one without the other misleads.
	// The provider doesn't use them. They are in the snapshot for who does.
	AdditionalProperties json.RawMessage       `json:"additionalProperties,omitempty"`
	PatternProperties    map[string]*rawSchema `json:"patternProperties,omitempty"`
}

// flexType is CFN's own real "type" field -- almost always a bare
// string ("string"/"object"/...), but confirmed live this session
// against the real registry (AWS::ApiGateway::DomainNameV2, among
// others) to sometimes be a real JSON-Schema-draft array-of-types
// ("["string","null"]", a real nullable-type convention). Resolves to
// the first non-"null" entry -- this package already models optionality
// through Required/ReadOnly, not through the type union itself, so
// "null" carries no extra real signal here.
type flexType string

func (t *flexType) UnmarshalJSON(data []byte) error {
	var s string
	if err := json.Unmarshal(data, &s); err == nil {
		*t = flexType(s)
		return nil
	}
	var arr []string
	if err := json.Unmarshal(data, &arr); err != nil {
		return fmt.Errorf("flexType: %w", err)
	}
	for _, v := range arr {
		if v != "null" {
			*t = flexType(v)
			return nil
		}
	}
	*t = ""
	return nil
}

// ResourceSchema is one real CFN resource-provider schema file's own,
// real top-level shape -- the fields this package actually reads. See
// this package's own doc comment for readOnlyProperties/
// createOnlyProperties/primaryIdentifier's own real, separate-from-
// properties role.
type ResourceSchema struct {
	TypeName             string                `json:"typeName"`
	Description          string                `json:"description"`
	Properties           map[string]*rawSchema `json:"properties"`
	Definitions          map[string]*rawSchema `json:"definitions"`
	Required             []string              `json:"required"`
	ReadOnlyProperties   []string              `json:"readOnlyProperties"`
	CreateOnlyProperties []string              `json:"createOnlyProperties"`
	PrimaryIdentifier    []string              `json:"primaryIdentifier"`

	// WriteOnlyProperties are the ones that AWS takes and never shows again.
	WriteOnlyProperties  []string        `json:"writeOnlyProperties,omitempty"`
	AdditionalProperties json.RawMessage `json:"additionalProperties,omitempty"`

	// Handlers has what AWS can do with the type: create, read, update, delete
	// and list, each with the permissions that it takes. It is empty for a type
	// that Cloud Control can't do anything with, and nil in a snapshot of v4.0.0
	// or older, which doesn't say.
	Handlers map[string]json.RawMessage `json:"handlers"`
}

// lacks are the operations that a type can't be offered without and that AWS
// doesn't have for it.
func (rs *ResourceSchema) lacks() []string {
	var out []string
	if rs.Handlers == nil {
		return nil
	}
	for _, op := range []string{"create", "read", "delete"} {
		if _, ok := rs.Handlers[op]; !ok {
			out = append(out, op)
		}
	}
	return out
}

// ParseResourceSchema parses one real, raw CFN schema file's bytes.
func ParseResourceSchema(data []byte) (*ResourceSchema, error) {
	var rs ResourceSchema
	if err := json.Unmarshal(data, &rs); err != nil {
		return nil, fmt.Errorf("parse CFN resource schema: %w", err)
	}
	if rs.TypeName == "" {
		return nil, fmt.Errorf("parse CFN resource schema: missing typeName")
	}
	if rs.Handlers == nil {
		rs.Handlers = map[string]json.RawMessage{} // AWS says nothing, and that is how it says none
	}
	return &rs, nil
}

// BuiltResource is one real CFN resource type, translated and ready for
// internal/cloudformation/server to serve real tfplugin6 RPCs against.
type BuiltResource struct {
	TypeName         string // real "AWS::<Namespace>::<Type>"
	ResourceTypeName string // the name in this provider (NameOf)
	Schema           *tfprotov6.Schema
	ObjectType       tftypes.Type
	// PrimaryIdentifier has the attributes that say which resource it is, in
	// AWS's order and each by its path: [[queue_url]], or [[schedule schedule_id]]
	// for one inside an object.
	PrimaryIdentifier [][]string
	WireNames         WireNames
}

// WireNames has AWS's own name for each attribute of an object, by the name of
// the attribute ("queue_arn" -> "QueueArn"), and the same for what is inside it.
// A list has the names of its elements.
//
// The names are recorded and not computed, because snake_case can't be turned
// back: "kms_key_arn" can have been KmsKeyArn or KmsKeyARN.
//
// Something without names here is a single value, or one that the schema leaves
// open (a map, a JSON policy). Its keys belong to the user and go both ways as
// they are.
type WireNames map[string]*wireName

type wireName struct {
	Real     string
	Children WireNames
	// ReadOnly is what only AWS sets, and CreateOnly what a change can't touch.
	// Each is about this property and what is inside it, and not about the
	// object that it is in. WriteOnly is what AWS never shows again.
	ReadOnly, CreateOnly, WriteOnly bool
}

// Hides says whether AWS never shows some of what the names are for.
func (names WireNames) Hides() bool {
	for _, n := range names {
		if n.WriteOnly || n.Children.Hides() {
			return true
		}
	}
	return false
}

// Note mirrors every other real schema-source package's identical real
// role (internal/schema.Note, internal/discoverydoc.Note,
// internal/resourcemap.Note): a specific, worth-surfacing translation
// decision, never silently dropped.
type Note struct {
	TypeName string
	Detail   string
}

// Build converts every real, parsed CFN resource schema in files into a
// real BuiltResource, keyed by ResourceTypeName (NameOf).
//
// Two types with one name are an error. Either of them would be missing from
// the provider, and a note about it is easy to miss: that is how five types
// were missing up to v4.0.0. One of the two needs a place in the list of short
// names, or has to lose its place there.
func Build(files map[string]*ResourceSchema) (map[string]*BuiltResource, []Note, error) {
	out := make(map[string]*BuiltResource, len(files))
	var notes []Note

	typeNames := make([]string, 0, len(files))
	for tn := range files {
		typeNames = append(typeNames, tn)
	}
	sort.Strings(typeNames)

	for _, typeName := range typeNames {
		rs := files[typeName]
		if lacks := rs.lacks(); len(lacks) > 0 {
			notes = append(notes, Note{TypeName: typeName, Detail: "not offered, because AWS has no " + strings.Join(lacks, ", ") + " for it"})
			continue
		}
		tr := uschema.NewTranslator()

		root := convertSchema(&rawSchema{Type: "object", Properties: rs.Properties, Required: rs.Required}, rs.Definitions, map[string]bool{})
		applyReadOnly(root, rs.ReadOnlyProperties)
		fixed := slices.Clone(rs.CreateOnlyProperties)
		if _, ok := rs.Handlers["update"]; !ok && rs.Handlers != nil {
			for name := range rs.Properties { // AWS has no way to change any of them
				fixed = append(fixed, "/properties/"+name)
			}
		}
		for word, ptrs := range map[string][]string{createOnly: fixed, writeOnly: rs.WriteOnlyProperties} {
			for _, ptr := range ptrs {
				mark(root, strings.Split(strings.TrimPrefix(ptr, "/"), "/"), func(s *openapi3.Schema) {
					if s.Extensions == nil {
						s.Extensions = map[string]any{}
					}
					s.Extensions[word] = true
				})
			}
		}

		attrs := tr.BuildTopLevel(root, typeName)
		markServerDefaultable(attrs)
		if len(attrs) == 0 {
			notes = append(notes, Note{TypeName: typeName, Detail: "no usable top-level properties -- skipped"})
			continue
		}
		for _, n := range tr.Notes {
			notes = append(notes, Note{TypeName: typeName, Detail: n.Path + ": " + n.Detail})
		}

		block := &tfprotov6.SchemaBlock{Version: 1, Attributes: attrs}
		schema := &tfprotov6.Schema{Version: 1, Block: block}
		objType := attrsObjectType(attrs)
		wireNames := namesOf(root, objType)

		resolvedName := NameOf(typeName)
		if other := out[resolvedName]; other != nil {
			return nil, nil, fmt.Errorf("%s and %s are both called %s: see the list in internal/cloudformation/naming.go", other.TypeName, typeName, resolvedName)
		}

		primaryID := make([][]string, 0, len(rs.PrimaryIdentifier))
		for _, ptr := range rs.PrimaryIdentifier {
			var path []string
			for _, name := range strings.Split(strings.TrimPrefix(ptr, "/properties/"), "/") {
				path = append(path, uschema.ToSnakeCase(name))
			}
			primaryID = append(primaryID, path)
		}

		out[resolvedName] = &BuiltResource{
			TypeName:          typeName,
			ResourceTypeName:  resolvedName,
			Schema:            schema,
			ObjectType:        objType,
			PrimaryIdentifier: primaryID,
			WireNames:         wireNames,
		}
	}

	return out, notes, nil
}

// SplitTypeName splits a real "AWS::<Namespace>::<Type>" into its real
// namespace and type segments -- every real file this package has ever
// parsed (the live registry, confirmed during the coverage investigation:
// 1,705/1,706 real files) has exactly two "::" separators; the one real
// exception (Alexa::ASK::Skill) is not an AWS:: type at all and is
// filtered by the caller (fetch.go) before this function ever sees it.
// Exported (UBI-98): main.go's own --dump-namespaces uses this directly
// on BuiltResource.TypeName to get the real, authoritative namespace a
// CFN-sourced resource's own SDK package identity should use, instead
// of sdk/codegen/ir's own mechanical flat-name split.
func SplitTypeName(typeName string) (namespace, resourceType string) {
	parts := strings.Split(typeName, "::")
	if len(parts) != 3 {
		return "", typeName
	}
	return parts[1], parts[2]
}

// createOnly and writeOnly are the extensions that say so on a property.
//
// openapi3.Schema has a WriteOnly of its own, and it isn't used. For the
// translator that is an attribute that Terraform keeps out of the state, and
// ubx needs the value there to see that it is still the same.
const (
	createOnly = "createOnly"
	writeOnly  = "writeOnly"
)

// mark calls f for the property at a path, such as [properties Endpoint
// Address] or [properties Rules * Id], in every branch that has it.
// convertSchema makes a schema of its own for each use of a definition, so
// this is about the one path only.
func mark(s *openapi3.Schema, path []string, f func(*openapi3.Schema)) {
	if len(path) == 0 {
		f(s)
		return
	}
	switch p := s.Properties[path[0]]; {
	case p != nil:
		mark(p.Value, path[1:], f)
	case (path[0] == "*" || path[0] == "items") && s.Items != nil:
		mark(s.Items.Value, path[1:], f)
	case path[0] == "properties":
		mark(s, path[1:], f)
	}
	for _, branches := range []openapi3.SchemaRefs{s.OneOf, s.AnyOf, s.AllOf} {
		for _, b := range branches {
			mark(b.Value, path, f)
		}
	}
}

// applyReadOnly marks the properties that only AWS sets. An object with
// nothing but such properties is one itself, and so is a list of them.
func applyReadOnly(root *openapi3.Schema, ptrs []string) {
	for _, ptr := range ptrs {
		mark(root, strings.Split(strings.TrimPrefix(ptr, "/"), "/"), func(s *openapi3.Schema) { s.ReadOnly = true })
	}
	var whole func(s *openapi3.Schema) bool
	whole = func(s *openapi3.Schema) bool {
		if s.Items != nil {
			s.ReadOnly = whole(s.Items.Value) || s.ReadOnly
		}
		n, all := 0, true
		eachProperty(s, func(_ string, p *openapi3.Schema) {
			n++
			all = whole(p) && all
		})
		s.ReadOnly = s.ReadOnly || n > 0 && all
		return s.ReadOnly
	}
	whole(root)
}

// convertSchema converts one real CFN schema node into a real, already-
// resolved *openapi3.Schema -- $ref resolved directly against
// definitions (a real, single-file, flat resolution: every real CFN
// resource schema this package has read defines and references its own
// "definitions" locally, never an external file), with a real cycle
// guard (active, keyed by ref name) mirroring internal/discoverydoc's
// own identical real one. oneOf/anyOf/allOf are populated directly on
// the returned Schema's own real fields (not resolved here) --
// Translator's own existing buildComposedType/buildUnion/buildAllOf
// already handle real CFN composition (confirmed live this session's own
// arc: the identical mechanism catches Datadog's real indirect oneOf
// cycles) with zero special-casing needed for CFN specifically.
func convertSchema(raw *rawSchema, definitions map[string]*rawSchema, active map[string]bool) *openapi3.Schema {
	if raw == nil {
		return openapi3.NewSchema()
	}
	if raw.Ref != "" {
		defName := strings.TrimPrefix(raw.Ref, "#/definitions/")
		if active[defName] {
			return openapi3.NewSchema()
		}
		target, ok := definitions[defName]
		if !ok {
			return openapi3.NewSchema()
		}
		active[defName] = true
		resolved := convertSchema(target, definitions, active)
		delete(active, defName)
		return resolved
	}

	var s *openapi3.Schema
	switch raw.Type {
	case "object":
		s = openapi3.NewObjectSchema()
		for _, name := range sortedRawSchemaKeys(raw.Properties) {
			child := convertSchema(raw.Properties[name], definitions, active)
			s.WithPropertyRef(name, openapi3.NewSchemaRef("", child))
		}
		s.Required = raw.Required
	case "array":
		s = openapi3.NewArraySchema()
		s.Items = openapi3.NewSchemaRef("", convertSchema(raw.Items, definitions, active))
	case "string":
		s = openapi3.NewStringSchema()
		for _, e := range raw.Enum {
			if str, ok := e.(string); ok {
				s.Enum = append(s.Enum, str)
			}
		}
	case "integer", "number":
		s = openapi3.NewFloat64Schema()
	case "boolean":
		s = openapi3.NewBoolSchema()
	default:
		// Real, honest fallback for a composition-only node (oneOf/anyOf/
		// allOf with no "type" of its own -- a real, common real CFN
		// shape, confirmed live) or a genuinely untyped node.
		s = openapi3.NewSchema()
	}
	s.Description = raw.Description
	for _, alt := range raw.OneOf {
		s.OneOf = append(s.OneOf, openapi3.NewSchemaRef("", convertSchema(alt, definitions, active)))
	}
	for _, alt := range raw.AnyOf {
		s.AnyOf = append(s.AnyOf, openapi3.NewSchemaRef("", convertSchema(alt, definitions, active)))
	}
	for _, alt := range raw.AllOf {
		one := convertSchema(alt, definitions, active)
		if raw.Type == "" && (one.Type.Is("string") || one.Type.Is("number") || one.Type.Is("boolean")) {
			// A single value with something said about it, which is how AWS
			// writes a default beside a $ref. The translator would make an
			// object without attributes of it.
			one.Description = cmp.Or(raw.Description, one.Description)
			return one
		}
		s.AllOf = append(s.AllOf, openapi3.NewSchemaRef("", one))
	}
	return s
}

// namesOf has the names for a value of type t, which the translator made from
// s. It goes by the type, so that it has a name wherever the translator made an
// attribute and nowhere else.
func namesOf(s *openapi3.Schema, t tftypes.Type) WireNames {
	if l, ok := t.(tftypes.List); ok && s.Items != nil {
		return namesOf(s.Items.Value, l.ElementType)
	}
	obj, ok := t.(tftypes.Object)
	if !ok {
		return nil
	}
	out := WireNames{}
	eachProperty(s, func(name string, p *openapi3.Schema) {
		attr := uschema.ToSnakeCase(name)
		at, ok := obj.AttributeTypes[attr]
		if !ok {
			return
		}
		if out[attr] == nil {
			out[attr] = &wireName{Real: name, ReadOnly: p.ReadOnly, CreateOnly: p.Extensions[createOnly] != nil, WriteOnly: p.Extensions[writeOnly] != nil}
		}
		// Two branches can have the property, each with something else in it.
		for child, n := range namesOf(p, at) {
			if out[attr].Children == nil {
				out[attr].Children = WireNames{}
			}
			if out[attr].Children[child] == nil {
				out[attr].Children[child] = n
			}
		}
	})
	return out
}

// eachProperty calls f for every property of an object, those of its oneOf,
// anyOf and allOf included. Its own come first.
func eachProperty(s *openapi3.Schema, f func(name string, p *openapi3.Schema)) {
	names := make([]string, 0, len(s.Properties))
	for name := range s.Properties {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		f(name, s.Properties[name].Value)
	}
	for _, branches := range []openapi3.SchemaRefs{s.OneOf, s.AnyOf, s.AllOf} {
		for _, b := range branches {
			eachProperty(b.Value, f)
		}
	}
}

func sortedRawSchemaKeys(m map[string]*rawSchema) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// attrsObjectType builds the real tftypes.Object type a
// []*tfprotov6.SchemaAttribute's own top-level shape needs -- the
// identical real construction internal/dynserver/build.go and
// internal/discoverydoc's own callers already do for every other real
// schema source, restated here (three real, small, independent packages,
// not a shared helper) rather than reaching across an internal package
// boundary for one small function.
func attrsObjectType(attrs []*tfprotov6.SchemaAttribute) tftypes.Type {
	fields := make(map[string]tftypes.Type, len(attrs))
	for _, a := range attrs {
		if a.NestedType != nil {
			fields[a.Name] = nestedObjectType(a.NestedType)
			continue
		}
		fields[a.Name] = a.Type
	}
	return tftypes.Object{AttributeTypes: fields}
}

func nestedObjectType(o *tfprotov6.SchemaObject) tftypes.Type {
	fields := make(map[string]tftypes.Type, len(o.Attributes))
	for _, a := range o.Attributes {
		if a.NestedType != nil {
			fields[a.Name] = nestedObjectType(a.NestedType)
			continue
		}
		fields[a.Name] = a.Type
	}
	obj := tftypes.Object{AttributeTypes: fields}
	switch o.Nesting {
	case tfprotov6.SchemaObjectNestingModeList:
		return tftypes.List{ElementType: obj}
	case tfprotov6.SchemaObjectNestingModeSet:
		return tftypes.Set{ElementType: obj}
	case tfprotov6.SchemaObjectNestingModeMap:
		return tftypes.Map{ElementType: obj}
	default:
		return obj
	}
}

// IdentityAttrs returns the ubx attribute names that identify one
// instance of this resource type, in the resource's own declared order.
//
// This is CloudFormation's own `primaryIdentifier`, translated from its
// CFN-cased property names into the snake_case attribute names ubx
// actually sees, via the same WireNames map every other translation here
// goes through.
//
// It exists because identity has no channel in the tfplugin6 schema. A
// SchemaAttribute can say Required, Optional, Computed or Sensitive, and
// none of those means "this is how you find the resource again". ubx
// therefore had to guess, and guessed the Terraform way: an attribute
// literally named "id", or failing that the Required ones. A CCAPI
// resource has neither. Its identifier is in readOnlyProperties, so it is
// Computed, and ubx's derivation deliberately excludes Computed
// attributes as unstable. The result was that ubx recorded no lookup key
// for 10% of AWS resource types and a key missing the identifier for
// another 53%, which left those resources undeletable and, worse, outside
// drift detection entirely.
//
// Reported through the snapshot rather than the protocol: the schema is
// HashiCorp's wire format and not ours to extend, while the snapshot is
// already ours and already travels with the provider.
//
// For an identifier inside an object it is the object, because ubx looks a
// resource up by attributes at the top. The provider takes the identifier out
// of it.
func (b *BuiltResource) IdentityAttrs() []string {
	if b == nil || len(b.PrimaryIdentifier) == 0 {
		return nil
	}
	have := map[string]bool{}
	if b.Schema != nil && b.Schema.Block != nil {
		for _, a := range b.Schema.Block.Attributes {
			have[a.Name] = true
		}
	}
	out := make([]string, 0, len(b.PrimaryIdentifier))
	for _, path := range b.PrimaryIdentifier {
		name := path[0]
		if slices.Contains(out, name) {
			continue
		}
		if !have[name] {
			// A primary identifier naming an attribute this resource does
			// not actually expose is a real translation gap, not something
			// to paper over: reporting a partial identity would produce a
			// lookup that silently cannot re-find the resource, which is
			// the exact failure this mechanism exists to end. Report
			// nothing and let ubx fall back rather than report a lie.
			return nil
		}
		out = append(out, name)
	}
	return out
}

// markServerDefaultable turns every plain-Optional attribute into
// Optional+Computed, recursively (UBI-268).
//
// tfplugin's Optional-alone means "you may set this, and if you do not,
// nothing will". Optional+Computed means "you may set this, and if you do
// not, the provider will". Almost every optional CloudFormation property
// is the second, and this source declared all of them as the first: zero
// Optional+Computed attributes across 15,967, measured against the real
// registry.
//
// That is not a bug in a rule, it is a rule that could never fire.
// uschema.fieldPolicy is a strict three-way over one schema's own
// signals, and its own doc comment says where the combination comes from:
// uschema.MergeResourceAttributes, combining a create-request schema with
// a read-response schema. Every other source calls it. CloudFormation
// cannot, because the registry publishes ONE schema per resource. There is
// no second schema to merge.
//
// So the combination has to be asserted rather than derived, and the
// question is what to assert it from. The answer, measured rather than
// assumed, is that the registry does not carry the information:
//
//   - 153 of 8,051 optional properties (1.9%) carry a `default`.
//   - 229 (2.8%) have a description whose prose implies one. Combined
//     coverage with `default` is 4.5%.
//   - Every other field the registry publishes was enumerated. None
//     indicates server-defaulting.
//
// None of that would have fixed the case this came from. AWS::SQS::Queue
// has no property with a `default` at all, and MaximumMessageSize matches
// no prose pattern, yet AWS sets it, SqsManagedSseEnabled and
// VisibilityTimeout at creation. A modify that did not mention them
// planned to REMOVE all three from a live queue.
//
// HashiCorp's own awscc provider generates from this identical registry
// and reached the same conclusion. Its aws_sqs_queue declares 7
// Optional+Computed, 2 Computed-only (the readOnlyProperties), and zero
// Optional-only, including for the two attributes that carry no signal.
// It applies the blanket rule too.
//
// The asymmetry settles it. Declaring Optional+Computed for a property
// nothing actually defaults is conservative: a consumer keeps a value it
// could have discarded. Declaring Optional-alone for one that IS defaulted
// is destructive: a consumer strips a real setting from live
// infrastructure, which is what nearly happened.
//
// readOnly attributes are untouched: they arrive Computed and NOT
// Optional, which is the stronger, accurate statement that a user cannot
// set them at all. Preserving that distinction is load-bearing on the
// consuming side, where "the provider owns this outright" and "the
// provider may supply this" answer different questions (ubiquex UBI-268's
// own predicate split, which landed first precisely so this change would
// not silently suppress drift on ~8,000 attributes).
//
// A property that AWS never shows again (writeOnlyProperties) is one of these
// too. What is left out of a program then keeps the value that the state has,
// and the state has the one that was sent.
func markServerDefaultable(attrs []*tfprotov6.SchemaAttribute) {
	for _, a := range attrs {
		if a == nil {
			continue
		}
		if a.Optional && !a.Computed {
			a.Computed = true
		}
		if a.NestedType != nil {
			markServerDefaultable(a.NestedType.Attributes)
		}
	}
}
