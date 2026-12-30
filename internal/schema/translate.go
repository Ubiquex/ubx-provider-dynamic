// Package schema translates real OpenAPI 3.x schemas into tfplugin's own
// (protocol v6) type system -- UBI-158 Phase 1's own "hard, load-bearing"
// layer.
//
// The two type systems are not isomorphic, and this package's central
// discipline is: where translation is genuinely lossy, say so, in a Note
// attached to the field it happened on, rather than silently flattening.
// See Translator.Notes and each lossy case's own comment below for exactly
// which OpenAPI shapes lose information and what they degrade to.
//
// This package builds tfprotov6 nested ATTRIBUTES (SchemaAttribute.NestedType,
// a real protocol v6 feature -- see tfprotov6/schema.go's own
// SchemaObject/SchemaObjectNestingMode), not the legacy block-nesting
// mechanism (SchemaNestedBlock). Nested attributes are the correct fit for
// OpenAPI's own properties-of-an-object shape: they're addressed and typed
// like any other attribute, with no separate block-vs-attribute config
// syntax distinction for a caller to reconcile against JSON's own single,
// uniform object shape.
package schema

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// Note is one real, specific translation decision worth surfacing --
// attached to the dotted field path it happened on (e.g.
// "repository.license.oneOf") so a reader can find it in the source spec.
type Note struct {
	Path   string
	Detail string
}

// Translator accumulates Notes across every BuildAttribute call it makes,
// so a caller translating an entire resource's request/response schemas can
// report every lossy decision made along the way in one place.
type Translator struct {
	Notes []Note
	seen  map[string]bool
	// objects has what Object says of a schema. nil is an answer too.
	objects map[key]*openapi3.Schema
	// inside is what Object wants to know about the schema that is next.
	inside bool

	// active is the stack of *openapi3.Schema pointers currently being
	// expanded, by object identity -- cycle detection for genuinely
	// self-referential OpenAPI schemas (confirmed real: Datadog's own
	// published spec recurses through at least one schema this way, found
	// by this translator hanging and growing without bound against the
	// real spec before this guard existed, not by inspection). kin-openapi
	// resolves every reference to a single component schema to the SAME
	// *Schema pointer (its own loader deduplicates by $ref, never clones),
	// so pointer identity is a reliable, cheap cycle test -- no need to
	// hash or deep-compare schema content.
	active []*openapi3.Schema
	// maxDepth is defense-in-depth against a pathological but non-cyclic
	// chain (deeply nested allOf/oneOf compositions with no repeated
	// pointer) -- real specs this translator has been run against never
	// approach this; it exists so a shape neither GitHub's nor Datadog's
	// spec happens to exercise still can't hang this translator the way
	// the missing cycle guard did.
	maxDepth int
}

const defaultMaxDepth = 60

// NewTranslator returns a ready-to-use Translator.
func NewTranslator() *Translator {
	return &Translator{seen: map[string]bool{}, objects: map[key]*openapi3.Schema{}, maxDepth: defaultMaxDepth}
}

// enterObject pushes s onto the active-expansion stack, returning false
// (and recording a Note) if s is already being expanded higher up the same
// call stack (a real cycle) or the stack is already at maxDepth. Callers
// must call exitObject when done, but only if enterObject returned true.
func (t *Translator) enterObject(s *openapi3.Schema, path string) bool {
	for _, a := range t.active {
		if a == s {
			t.note(path, "schema is self-referential (a real recursive structure this OpenAPI document defines on purpose, e.g. a tree-shaped field) -- recursion stops here rather than expanding forever; this occurrence is typed as dynamic instead of its real nested shape")
			return false
		}
	}
	if len(t.active) >= t.maxDepth {
		t.note(path, "schema nesting exceeded this translator's depth limit (%d) -- typed as dynamic rather than continuing to expand", t.maxDepth)
		return false
	}
	t.active = append(t.active, s)
	return true
}

func (t *Translator) exitObject() {
	t.active = t.active[:len(t.active)-1]
}

func (t *Translator) note(path, format string, args ...any) {
	detail := fmt.Sprintf(format, args...)
	key := path + "\x00" + detail
	if t.seen[key] {
		return
	}
	t.seen[key] = true
	t.Notes = append(t.Notes, Note{Path: path, Detail: detail})
}

// fieldPolicy is BuildAttribute's own optionality decision, computed once
// per field from OpenAPI's real, distinct optionality signals -- required
// (an object-level list of property names, not a per-property flag),
// readOnly (server-only, never accepted in a request). writeOnly (accepted in
// a request, never returned in a response) isn't one of them: a WriteOnly
// attribute of protocol v6 has to be null in the state, and here the state
// keeps what was sent, so that the next plan can compare. tfplugin's own
// three-way Required/Optional/Computed is a clean, exact fit for the first
// two *within a single schema* (a request
// body alone, or a response body alone); resourcemap's own per-resource
// merge (combining a create-request schema with a read-response schema) is
// what produces the Optional+Computed ("provider may default this")
// combination real resources need -- this package only ever sees one
// schema at a time and has no basis to decide that on its own.
type fieldPolicy struct {
	required bool
	readOnly bool
}

func (p fieldPolicy) apply(attr *tfprotov6.SchemaAttribute) {
	switch {
	case p.readOnly:
		attr.Computed = true
	default:
		if p.required {
			attr.Required = true
		} else {
			attr.Optional = true
		}
	}
}

// BuildAttribute translates one named OpenAPI schema into a complete
// tfprotov6.SchemaAttribute -- recursing into nested objects/arrays as
// needed. path is a dotted, human-readable location (e.g.
// "full-repository.owner.login") used only for Notes.
func (t *Translator) BuildAttribute(name string, sr *openapi3.SchemaRef, policy fieldPolicy, path string) *tfprotov6.SchemaAttribute {
	attr := &tfprotov6.SchemaAttribute{Name: name}
	policy.apply(attr)
	defer func(was bool) { t.inside = was }(t.inside)
	t.inside = t.inside || Joined(sr)

	s := deref(sr)
	if s == nil {
		attr.Type = tftypes.DynamicPseudoType
		t.note(path, "schema reference could not be resolved -- typed as dynamic")
		return attr
	}

	if s.Description != "" {
		attr.Description = s.Description
	}
	if s.Deprecated {
		attr.Deprecated = true
	}

	if o := t.object(s); o != nil {
		if attrs, ok := t.properties(s, o, path); ok {
			attr.NestedType = &tfprotov6.SchemaObject{Attributes: attrs, Nesting: tfprotov6.SchemaObjectNestingModeSingle}
		} else {
			attr.Type = tftypes.DynamicPseudoType // properties has a Note about it
		}
		return attr
	}

	if o, at, how := t.elements(s); o != nil {
		elements, ok := t.properties(at, o, path+how.path)
		if !ok {
			attr.Type = tftypes.DynamicPseudoType
			return attr
		}
		attr.NestedType = &tfprotov6.SchemaObject{Attributes: elements, Nesting: how.nesting}
		return attr
	}

	attr.Type = t.buildType(s, path)
	return attr
}

type container struct {
	nesting tfprotov6.SchemaObjectNestingMode
	path    string
}

// elements is the object that a list or a map has for elements, and the schema
// it is from, or nil if s is no such thing.
func (t *Translator) elements(s *openapi3.Schema) (o, from *openapi3.Schema, how container) {
	switch s = Said(s); {
	case len(s.OneOf) > 0 || len(s.AnyOf) > 0:
		return nil, nil, how
	case s.Type.Is("array"):
		from, how = deref(s.Items), container{tfprotov6.SchemaObjectNestingModeList, "[]"}
	case isObjectType(s):
		from, how = deref(s.AdditionalProperties.Schema), container{tfprotov6.SchemaObjectNestingModeMap, "{}"}
	}
	return t.object(from), from, how
}

// BuildTopLevel translates an object schema's own top-level properties
// directly into a []*SchemaAttribute -- the shape a resource's own root
// tfprotov6.SchemaBlock.Attributes needs (a resource's own top level has no
// wrapping NestedType slot the way a nested field does; BuildAttribute
// itself is for translating a NAMED field within some containing object,
// not a document's own top-level request/response body).
//
// The base of a resource has attributes that every resource needs: in Azure
// id, name, type, location and tags are in a part (allOf) of the schema, and
// often in a part of that part.
func (t *Translator) BuildTopLevel(s *openapi3.Schema, path string) []*tfprotov6.SchemaAttribute {
	o := t.object(s)
	if o == nil {
		return nil
	}
	attrs, _ := t.properties(s, o, path)
	return attrs
}

type key struct {
	s      *openapi3.Schema
	inside bool
}

// object is Object, done once for each schema.
func (t *Translator) object(s *openapi3.Schema) *openapi3.Schema {
	if s == nil {
		return nil
	}
	o, had := t.objects[key{s, t.inside}]
	if !had {
		o = Object(s, t.inside)
		t.objects[key{s, t.inside}] = o
	}
	return o
}

// properties translates every property of o, which is s as one object, sorted
// by name. The Properties of OpenAPI are a Go map, which has no order.
//
// It answers with false if s is inside itself, or too deep. The guard goes by s,
// which is the same for every use of a definition, and not by o, which is new
// each time.
func (t *Translator) properties(s, o *openapi3.Schema, path string) ([]*tfprotov6.SchemaAttribute, bool) {
	if !t.enterObject(s, path) {
		return nil, false
	}
	defer t.exitObject()
	if branches := len(s.OneOf) + len(s.AnyOf); branches > 0 {
		t.note(path, "one of %d objects -- has the properties of every one of them, all optional; that a value can only be one of them, and what each of them requires, is not in this schema", branches)
	}

	attrs := make([]*tfprotov6.SchemaAttribute, 0, len(o.Properties))
	for _, name := range slices.Sorted(maps.Keys(o.Properties)) {
		p := o.Properties[name]
		policy := fieldPolicy{required: slices.Contains(o.Required, name), readOnly: p != nil && ReadOnly(p)}
		attrs = append(attrs, t.BuildAttribute(ToSnakeCase(name), p, policy, path+"."+name))
	}
	return attrs, true
}

// value is the type of an object where only a type can be: inside a list or a
// map. An object that is inside itself is open.
func (t *Translator) value(s, o *openapi3.Schema, path string) (tftypes.Type, bool) {
	attrs, ok := t.properties(s, o, path)
	if !ok {
		return tftypes.DynamicPseudoType, false
	}
	return objectValueType(attrs), true
}

// buildType is the plain type of a schema: a scalar, a map, a list, or an
// object where no attribute can be.
func (t *Translator) buildType(s *openapi3.Schema, path string) tftypes.Type {
	if o := t.object(s); o != nil {
		value, _ := t.value(s, o, path)
		return value
	}
	switch {
	case len(s.OneOf) > 0:
		return t.buildComposedType(s, path, func() tftypes.Type { return t.buildUnion(s.OneOf, "oneOf", path) })
	case len(s.AnyOf) > 0:
		return t.buildComposedType(s, path, func() tftypes.Type { return t.buildUnion(s.AnyOf, "anyOf", path) })
	case Said(s) != s:
		return t.buildType(Said(s), path) // a part says what it is
	case s.Type.Is("array"):
		return t.buildArray(s, path)
	case isObjectType(s):
		return t.buildMap(s, path)
	case s.Type.Is("string"):
		return tftypes.String
	case s.Type.Is("integer"), s.Type.Is("number"):
		return tftypes.Number
	case s.Type.Is("boolean"):
		return tftypes.Bool
	default:
		// No `type` at all (legal in JSON Schema -- means "any"), or a
		// type this translator has no case for. Genuinely honest: this
		// is not an error, OpenAPI permits schema-less values, and
		// DynamicPseudoType is tfplugin's own real mechanism for "the
		// shape isn't known until a value actually arrives" -- not a
		// hack standing in for a missing case.
		t.note(path, "no concrete OpenAPI type (schema-less/`any`) -- typed as dynamic")
		return tftypes.DynamicPseudoType
	}
}

// buildArray is the type of a list where only a type can be, like a list in a
// list. It has no place for who sets what in its elements. The list that is an
// attribute itself is in elements.
func (t *Translator) buildArray(s *openapi3.Schema, path string) tftypes.Type {
	if s.Items == nil {
		t.note(path, "array with no `items` schema -- element typed as dynamic")
		return tftypes.List{ElementType: tftypes.DynamicPseudoType}
	}
	items := orEmpty(deref(s.Items))
	if o := t.object(items); o != nil {
		element, ok := t.value(items, o, path+"[]")
		if !ok {
			return element
		}
		return tftypes.List{ElementType: element}
	}
	return tftypes.List{ElementType: t.buildType(items, path+"[]")}
}

// buildMap translates an additionalProperties-shaped object (no fixed
// `properties`, or `properties` alongside a schema'd additionalProperties --
// the latter's own fixed properties are deliberately folded into the map's
// value type rather than kept as separate named attributes, since
// tfplugin's type system has no single construct for "an object with both
// some named fields and an open-ended remainder"; recorded as a Note, not
// silently dropped) into a tftypes.Map. A schema-less additionalProperties
// (bare `additionalProperties: true`, or an object with neither properties
// nor additionalProperties at all -- genuinely arbitrary JSON) has no
// element type to preserve at all and becomes DynamicPseudoType, not
// Map(String) -- picking String would silently reject any real response
// that returns a number/bool/nested-object value, which is exactly the
// kind of silent flattening this package exists not to do.
func (t *Translator) buildMap(s *openapi3.Schema, path string) tftypes.Type {
	if s.AdditionalProperties.Schema != nil {
		values := orEmpty(deref(s.AdditionalProperties.Schema))
		if o := t.object(values); o != nil {
			element, ok := t.value(values, o, path+"{}")
			if !ok {
				return element
			}
			return tftypes.Map{ElementType: element}
		}
		return tftypes.Map{ElementType: t.buildType(values, path+"{}")}
	}
	t.note(path, "object with no fixed properties and no typed additionalProperties -- genuinely arbitrary JSON, typed as dynamic")
	return tftypes.DynamicPseudoType
}

// buildUnion is the type of a value that isn't surely an object and can be one
// of several things. Objects have the properties of every branch, all of them
// optional, and Object has seen to that. Branches that are all the same scalar
// are that scalar. For anything else tfplugin has no type, so it is open.
//
// buildComposedType keeps a union that is inside itself from being built
// forever. The guard goes by the schema that has the oneOf or anyOf, which is
// the same for every use of it. In the logs pipeline of Datadog one of the
// processors is a pipeline, which has processors again.
func (t *Translator) buildComposedType(s *openapi3.Schema, path string, buildFn func() tftypes.Type) tftypes.Type {
	if !t.enterObject(s, path) {
		return tftypes.DynamicPseudoType
	}
	defer t.exitObject()
	return buildFn()
}

func (t *Translator) buildUnion(branches openapi3.SchemaRefs, kind, path string) tftypes.Type {
	resolved := make([]*openapi3.Schema, 0, len(branches))
	for _, b := range branches {
		if s := deref(b); s != nil {
			resolved = append(resolved, Said(s))
		}
	}
	if len(resolved) == 0 {
		t.note(path, "%s with no resolvable branches -- typed as dynamic", kind)
		return tftypes.DynamicPseudoType
	}

	if allPrimitive(resolved, "string") {
		t.note(path, "%s of %d string-typed branches -- collapsed to string (only per-branch format/description/enum metadata lost)", kind, len(resolved))
		return tftypes.String
	}
	if allPrimitive(resolved, "integer") || allPrimitive(resolved, "number") {
		t.note(path, "%s of %d numeric branches -- collapsed to number (only per-branch metadata lost)", kind, len(resolved))
		return tftypes.Number
	}
	if allPrimitive(resolved, "boolean") {
		t.note(path, "%s of %d boolean branches -- collapsed to bool", kind, len(resolved))
		return tftypes.Bool
	}

	t.note(path, "%s of %d structurally incompatible branches (mixed primitive/object/array) -- no static tfplugin type can represent this; typed as fully dynamic, opaque to Terraform's own type system", kind, len(resolved))
	return tftypes.DynamicPseudoType
}

// objectValueType builds the tftypes.Type a []*SchemaAttribute value would
// have as a VALUE (not wrapped in a SchemaObject/NestedType) -- used
// wherever an object shape appears somewhere other than an attribute's own
// direct NestedType slot (inside a Map's element type, a List buried inside
// another List).
//
// Real, confirmed finding, UBI-158 Phase 5 (the conformance gate): NEVER
// set tftypes.Object's own OptionalAttributes here, even though every
// non-Required field genuinely could carry one -- confirmed live against
// GitHub's own real github_full_repository (an object nested inside this
// type's own real "license"/"permissions"/"owner"-shaped fields) that
// terraform-plugin-go's own tftypes.Object.UsableAs panics UNCONDITIONALLY
// ("Objects with OptionalAttributes cannot be used.") the moment
// OptionalAttributes is non-empty -- confirmed directly against that
// library's own real source (tftypes/object.go), not assumed from
// behavior alone. This is a real, hard, load-bearing library constraint,
// not a version-specific bug to work around differently: state values
// (every ReadResource/ApplyResourceChange response this provider ever
// decodes) always flow through msgpack, which hits this exact panic path;
// OptionalAttributes is only ever safe for a resource's OWN top-level
// Block object (a completely separate code path,
// tfprotov6.SchemaBlock.ValueType(), never objectValueType). Every
// attribute in the returned Object is therefore always present, possibly
// null -- exactly what wire.FromJSON's own Object case already produces
// for a missing field (tftypes.NewValue(attrType, nil)), so this loses no
// real capability for how this translator's output actually gets used.
func objectValueType(attrs []*tfprotov6.SchemaAttribute) tftypes.Type {
	fields := make(map[string]tftypes.Type, len(attrs))
	for _, a := range attrs {
		fields[a.Name] = a.ValueType()
	}
	return tftypes.Object{AttributeTypes: fields}
}

func isObjectType(s *openapi3.Schema) bool {
	if s.Type.Is("object") {
		return true
	}
	// A schema with `properties` but no explicit `type` is object-shaped
	// in every real spec this translator has been checked against --
	// `type` is technically optional in JSON Schema.
	return s.Type == nil && (len(s.Properties) > 0 || s.AdditionalProperties.Schema != nil || s.AdditionalProperties.Has != nil)
}

func allPrimitive(schemas []*openapi3.Schema, want string) bool {
	for _, s := range schemas {
		if !s.Type.Is(want) {
			return false
		}
	}
	return true
}

func deref(ref *openapi3.SchemaRef) *openapi3.Schema {
	if ref == nil {
		return nil
	}
	return ref.Value
}

func orEmpty(s *openapi3.Schema) *openapi3.Schema {
	if s == nil {
		return &openapi3.Schema{}
	}
	return s
}

// ToSnakeCase converts an OpenAPI property name (any real casing/
// punctuation -- camelCase, kebab-case, and dotted names all appear in
// real specs) into ubx's own snake_case attribute-naming convention,
// matching the <provider>_<resource> convention resourcemap.go applies at
// the resource-type level. Exported (UBI-158 Phase 4): internal/smithy's
// own naming compatibility layer reuses this identical algorithm for
// Smithy's own PascalCase operation nouns -- the target convention is the
// exact same one, ubx's own snake_case, regardless of which schema source
// produced the name.
func ToSnakeCase(openAPIName string) string {
	var b strings.Builder
	prevLower := false
	for _, r := range openAPIName {
		switch {
		case r == '-' || r == '.' || r == ' ':
			b.WriteByte('_')
			prevLower = false
		case r >= 'A' && r <= 'Z':
			if prevLower {
				b.WriteByte('_')
			}
			b.WriteRune(r - 'A' + 'a')
			prevLower = false
		default:
			b.WriteRune(r)
			prevLower = r >= 'a' && r <= 'z' || (r >= '0' && r <= '9')
		}
	}
	return b.String()
}
