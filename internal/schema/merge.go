package schema

import (
	"slices"
	"sort"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// MergeResourceAttributes combines a resource's independently-translated
// create-request and read-response attribute sets into the single,
// consistent attribute list a tfplugin resource schema needs -- the
// resource-level optionality decision Translator itself deliberately
// leaves undecided (see fieldPolicy's own doc comment): a schema alone
// can't tell "settable, and the server may also default it" from "settable,
// full stop" or "server-only" -- that classification only exists once both
// sides of a real create/read pair are known.
//
// Rules, by where a field name appears:
//   - both sides, create Required: final Required (create's own type wins;
//     a mismatch against read's own type for the same name is real but rare
//     enough in practice not to need a distinct third outcome here).
//   - both sides, read genuinely readOnly (Computed, not Optional, not
//     Required): final Computed only, regardless of what create's own
//     translation of the same field name independently produced. A real
//     readOnly marker is the vendor's own statement that the field is
//     server-set -- create's own view of the same field name never
//     overrides that, whether create is silent about it (the asymmetric
//     case: Kubernetes's own ObjectMeta, where name/namespace are
//     genuinely settable on create and uid/resourceVersion/
//     creationTimestamp are not, and only the read-response schema says
//     so) or create ALSO carries the identical marker because create and
//     read share the literal same schema object (the symmetric case:
//     Google Compute's own Instance, where insert.request and get.response
//     both $ref the same schema, and selfLink/creationTimestamp/id/status
//     all carry a real, structural readOnly: true there). Create's own
//     agreement in the symmetric case is not independent confirmation
//     that the field is settable -- it is the same marker read twice off
//     one shared schema, so it cannot be evidence against itself.
//   - both sides, neither side says readOnly: final Optional+Computed --
//     the user may set it, or leave it for the server to default. This is
//     the only case this package still has no basis to override.
//   - both sides, and what the request takes is another kind of value than what
//     the answer has: two attributes, see ShownAs.
//   - create only: kept exactly as create's own translation produced it
//     (Required/Optional, WriteOnly if the request schema itself said so) --
//     a field the API accepts but never echoes back.
//   - read only: forced Computed, regardless of what the read schema's own
//     translation decided (even a field the response happens to mark
//     writeOnly -- unusual, but by definition unsettable here since create
//     never mentions it at all).
//
// UBI-248: three real bugs here, not one, found in two passes once a real
// create/read pair with a nested, asymmetrically-readOnly shared object
// was checked end to end (Kubernetes's own ObjectMeta, described above),
// and again once the fix for those two was checked against providers
// whose create/read pair shares one literal schema object.
//
// First: a field present on both sides used to keep create's own
// NestedType wholesale (a shallow struct copy, `merged := *c`), so a
// nested child's own read-side readOnly signal was never consulted at
// all -- nothing about merging the PARENT field ever revisited its
// children against read's own version of them, at any depth, for any
// provider whose create and read schemas both define the same nested
// object.
//
// Second, only visible once the first fix let read's own child attribute
// reach this function at all: "both sides, create not Required" was
// unconditionally forced to Optional+Computed even when read's own
// schema had already marked the field genuinely readOnly and create's
// own view of the same field name had not.
//
// Third: the fix for the second bug only covered the asymmetric case,
// gated on create NOT already independently agreeing the field was
// Computed-only -- reasoned at the time to be load-bearing for this
// package's own existing test (now TestBuild_TranslatesRealShape_
// ReadOnlyMergesToComputedOnly_EnumCarried, internal/discoverydoc),
// which models Pub/Sub's own Topic.state. Checking that test's own real
// spec directly found state DOES carry a real readOnly: true marker
// (Pub/Sub's create and get both $ref the identical Topic schema, same
// shape as Compute's Instance) -- the test was never a case with no
// marker, and asserting Optional+Computed for a field the vendor marks
// readOnly was itself the same class of bug as the first two, just
// gated on symmetric schema reuse instead of a missing nested-field
// check. Measured before removing this gate: 110 of 1,106 Azure resource
// pages and 71 of 1,562 Google resource pages showed a real Output
// properties section (Azure and Google reuse one schema across create
// and read on 1,675 of 1,753 real resource pairs checked, the dominant
// shape for both, not an edge case) -- Kubernetes and Cloudflare/GitHub/
// DigitalOcean's own create/read pairs are already mostly asymmetric, so
// they were already covered by the second bug's own fix and are
// unaffected by removing this gate.
func MergeResourceAttributes(create, read []*tfprotov6.SchemaAttribute) []*tfprotov6.SchemaAttribute {
	return (&Translator{}).Merge(create, read)
}

// Merge is MergeResourceAttributes for what this translator made of the request.
// It can say what the API shows under a name of its own (ShownAs).
func (t *Translator) Merge(create, read []*tfprotov6.SchemaAttribute) []*tfprotov6.SchemaAttribute {
	createByName := map[string]*tfprotov6.SchemaAttribute{}
	for _, a := range create {
		createByName[a.Name] = a
	}
	readByName := map[string]*tfprotov6.SchemaAttribute{}
	for _, a := range read {
		readByName[a.Name] = a
	}

	names := map[string]bool{}
	for _, a := range create {
		names[a.Name] = true
	}
	for _, a := range read {
		names[a.Name] = true
	}
	sorted := make([]string, 0, len(names))
	for n := range names {
		sorted = append(sorted, n)
	}
	sort.Strings(sorted)

	out := make([]*tfprotov6.SchemaAttribute, 0, len(sorted))
	for _, name := range sorted {
		c, cok := createByName[name]
		r, rok := readByName[name]
		switch {
		case cok && rok && !t.fits(c, r) && !names[ShownAs(name)]:
			shown := *r
			shown.Name = ShownAs(name)
			shown.Required, shown.Optional, shown.Computed, shown.WriteOnly = false, false, true, false
			if c.Computed && !c.Optional { // a request says that only the API sets it
				shown.Name = name
			} else {
				asked := *c
				asked.Computed = !c.Required && len(KeysIn(c.ValueType(), r.ValueType())) > 0
				out = append(out, &asked)
			}
			out = append(out, &shown)
		case cok && rok:
			merged := *c
			if c.NestedType != nil && r.NestedType != nil {
				merged.NestedType = &tfprotov6.SchemaObject{
					Attributes: t.Merge(c.NestedType.Attributes, r.NestedType.Attributes),
					Nesting:    c.NestedType.Nesting,
				}
			}
			readSaysReadOnly := r.Computed && !r.Optional && !r.Required
			switch {
			case readSaysReadOnly && c.Required && !c.Computed:
				// The API can't both want it from a request and be the only one that
				// sets it. In an answer, some specs say it of everything.
			case readSaysReadOnly:
				merged.Required, merged.Optional, merged.WriteOnly = false, false, false
				merged.Computed = true
			case !c.Required:
				merged.Optional = true
				merged.Computed = true
			}
			out = append(out, &merged)
		case cok:
			out = append(out, c)
		default:
			merged := *r
			merged.Required, merged.Optional, merged.WriteOnly = false, false, false
			merged.Computed = true
			out = append(out, &merged)
		}
	}
	return out
}

// ShownAs is the name for what an answer has under a name that a request takes
// something else for. A droplet of DigitalOcean is created with the slug of a
// region, and the answer has an object with everything about the region. The
// attribute region is the slug, and region_shown the object.
func ShownAs(name string) string { return name + "_shown" }

// KeysIn are the attributes of a shown object that can be what a request takes
// for it, the best one first. The slug is in the region, and the ID in each of
// the roles. There are none if the request takes an object too.
func KeysIn(request, shown tftypes.Type) []string {
	if of, ok := request.(tftypes.List); ok {
		if in, ok := shown.(tftypes.List); ok {
			return KeysIn(of.ElementType, in.ElementType)
		}
		return nil
	}
	in, ok := shown.(tftypes.Object)
	if !ok || request == nil {
		return nil
	}
	var out []string
	for _, name := range []string{"slug", "id", "uuid", "uid", "guid", "identifier", "login", "name"} {
		is := in.AttributeTypes[name]
		if is != nil && (is.Is(tftypes.String) || is.Is(tftypes.Number)) && (is.Equal(request) || request.Is(tftypes.DynamicPseudoType)) {
			out = append(out, name)
		}
	}
	return out
}

// fits is that the value of an answer can be in the attribute of a request.
func (t *Translator) fits(request, answer *tfprotov6.SchemaAttribute) bool {
	a, b := request.NestedType, answer.NestedType
	switch {
	case t.plain == nil:
		return true // a data source, or a provider that has no names for two
	case a != nil && b != nil && a.Nesting == b.Nesting:
		return true // what is in it is looked at by itself
	case b != nil && t.plain[request]:
		return false // the image of a droplet is a slug or a number, and never an object
	case answer.Computed && !answer.Optional && isOpen(answer.ValueType()) && !isOpen(request.ValueType()):
		return false // the API sets what it shows, and doesn't say what that is
	}
	return holds(request.ValueType(), answer.ValueType())
}

func isOpen(t tftypes.Type) bool { return t != nil && t.Is(tftypes.DynamicPseudoType) }

// holds is that a value of the type v can be one of the type t.
func holds(t, v tftypes.Type) bool {
	if t == nil || v == nil || t.Is(tftypes.DynamicPseudoType) || v.Is(tftypes.DynamicPseudoType) {
		return true // nobody knows
	}
	switch t := t.(type) {
	case tftypes.List:
		v, ok := v.(tftypes.List)
		return ok && holds(t.ElementType, v.ElementType)
	case tftypes.Map:
		if v, ok := v.(tftypes.Object); ok {
			for _, in := range v.AttributeTypes {
				if !holds(t.ElementType, in) {
					return false
				}
			}
			return true
		}
		v, ok := v.(tftypes.Map)
		return ok && holds(t.ElementType, v.ElementType)
	case tftypes.Object:
		of, isMap := v.(tftypes.Map)
		v, ok := v.(tftypes.Object)
		for name, in := range t.AttributeTypes {
			if other := v.AttributeTypes[name]; other != nil && !holds(in, other) || isMap && !holds(in, of.ElementType) {
				return false
			}
		}
		return ok || isMap
	}
	return t.Equal(v)
}

// AddChanges is create with what only a change takes, which the user can set
// then, like the archived of a repository at GitHub. The create itself has
// nothing to say it with, and a program that wants it there is refused.
//
// If a read shows something else under the name, it stays that: one attribute
// can't be both.
func AddChanges(create, change, read []*tfprotov6.SchemaAttribute) []*tfprotov6.SchemaAttribute {
	named := func(in []*tfprotov6.SchemaAttribute, name string) *tfprotov6.SchemaAttribute {
		for _, a := range in {
			if a.Name == name {
				return a
			}
		}
		return nil
	}
	inside := func(a *tfprotov6.SchemaAttribute) []*tfprotov6.SchemaAttribute {
		if a == nil || a.NestedType == nil {
			return nil
		}
		return a.NestedType.Attributes
	}
	out := slices.Clone(create)
	for _, a := range change {
		c, r := named(create, a.Name), named(read, a.Name)
		switch {
		case a.Computed:
		case c == nil && (r == nil || alike(a, r)):
			out = append(out, optional(a))
		case c != nil && c.NestedType != nil && a.NestedType != nil && c.NestedType.Nesting == a.NestedType.Nesting:
			more := *c
			more.NestedType = &tfprotov6.SchemaObject{Nesting: c.NestedType.Nesting, Attributes: AddChanges(inside(c), inside(a), inside(r))}
			out[slices.Index(out, c)] = &more
		}
	}
	return out
}

// alike is that two attributes can hold the same values.
func alike(a, b *tfprotov6.SchemaAttribute) bool {
	if a.NestedType != nil && b.NestedType != nil {
		return a.NestedType.Nesting == b.NestedType.Nesting
	}
	return a.NestedType == nil && b.NestedType == nil && a.Type.Equal(b.Type)
}

// optional is a without what it requires: what a change can't do without is no
// matter for a create.
func optional(a *tfprotov6.SchemaAttribute) *tfprotov6.SchemaAttribute {
	out := *a
	out.Optional, out.Required = out.Optional || out.Required, false
	return &out
}
