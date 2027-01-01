package standin

import (
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strings"
)

// shape is a schema with what it refers to and its allOf put together.
type shape struct {
	kind       string // object, array, string, integer, number, boolean, or "" for anything
	props      map[string]any
	required   map[string]bool
	closed     bool // additionalProperties: false
	values     any  // the schema of additionalProperties
	items      any
	branches   []any  // of oneOf or anyOf, or the kinds
	by         string // the discriminator, which says of a value which kind it is
	enum       []any
	format     string
	pattern    string
	defaultTo  any
	example    any
	minLength  int
	maxLength  int
	minimum    json.Number
	readOnly   bool
	writeOnly  bool
	createOnly bool // CloudFormation's createOnlyProperties
	nullable   bool
	settable   []string // x-ms-mutability
}

// fixed says whether only a create can set the property itself.
func (s *shape) fixed() bool {
	return s.createOnly || s.settable != nil && !s.readOnly && !slices.Contains(s.settable, "update")
}

// deepest is where generated values stop, except for what is required. No real
// answer needs more to show how it is built, and some schemas contain
// themselves.
const deepest = 6

func (s *Spec) shape(v any) *shape {
	sh := s.withoutKinds(v)
	ref, _ := asMap(v)["$ref"].(string)
	kinds := s.kinds()[ref]
	if ref == "" || len(kinds) == 0 {
		return sh
	}
	if known := s.shapes["kinds of "+ref]; known != nil {
		return known
	}
	// A value is one of the kinds, and the discriminator says which.
	out := *sh
	out.by = text(asMap(s.follow(v)["discriminator"])["propertyName"])
	for _, kind := range kinds {
		out.branches = append(out.branches, map[string]any{"allOf": []any{
			map[string]any{"$ref": kind.ref},
			map[string]any{"properties": map[string]any{out.by: map[string]any{"enum": []any{kind.value}, "default": kind.value}}},
		}})
	}
	s.shapes["kinds of "+ref] = &out
	return &out
}

// kindOfThing is the shape of the kind that a value is, or sh if it doesn't say.
func (s *Spec) kindOfThing(sh *shape, v any) *shape {
	is := asMap(v)[sh.by]
	if sh.by == "" || is == nil {
		return sh
	}
	for _, b := range sh.branches {
		if p := s.shape(s.shape(b).props[sh.by]); len(p.enum) == 1 && p.enum[0] == is {
			if one := s.with(sh, b); one != nil {
				one.by = sh.by
				return one
			}
		}
	}
	return sh
}

// withoutKinds is the shape of a schema by itself, which is what it is for as a
// part of another: a kind has everything of its base, and nothing of the other
// kinds.
func (s *Spec) withoutKinds(v any) *shape {
	m, _ := v.(map[string]any)
	ref, _ := m["$ref"].(string)
	if how, never := m["x-ms-mutability"], m["x-ms-secret"]; ref != "" && (how != nil || never != nil) {
		// Beside a reference it is about this one property.
		out := &shape{props: map[string]any{}, required: map[string]bool{}}
		out.add(s.shape(map[string]any{"$ref": ref}))
		out.add(s.shape(map[string]any{"x-ms-mutability": how, "x-ms-secret": never}))
		return out
	}
	if known := s.shapes[ref]; ref != "" && known != nil {
		return known
	}
	out := &shape{props: map[string]any{}, required: map[string]bool{}}
	if ref != "" {
		s.shapes[ref] = out
	}
	m = s.follow(v)
	for _, part := range list(m["allOf"]) {
		out.add(s.withoutKinds(part))
	}
	own := &shape{required: map[string]bool{}}
	own.kind, _ = m["type"].(string)
	own.props, _ = m["properties"].(map[string]any)
	for _, r := range list(m["required"]) {
		own.required[text(r)] = true
	}
	switch extra := m["additionalProperties"].(type) {
	case bool:
		own.closed = !extra
	case map[string]any:
		own.values = extra
	}
	if by := asMap(m["patternProperties"]); len(by) > 0 {
		// The name says which schema a property has. For a value that can be
		// sent any of them will do.
		own.closed, own.values = false, by[sortedKeys(by)[0]]
	}
	if most, ok := m["maxProperties"]; ok && number(most) == 0 {
		own.closed, own.values = true, nil // GitHub's {} beside an object with something in it
	}
	if not := asMap(m["not"]); len(list(not["required"])) == 1 {
		// Cloudflare's "origin, and not integration", where the one that is left
		// out has a schema all the same.
		if name := text(list(not["required"])[0]); own.props[name] != nil && !own.required[name] {
			own.props = maps.Clone(own.props)
			delete(own.props, name)
		}
	}
	if own.items = m["items"]; own.kind == "" && own.items != nil {
		own.kind = "array"
	}
	if own.kind == "" && (len(own.props) > 0 || own.values != nil) {
		own.kind = "object"
	}
	if own.branches = list(m["oneOf"]); own.branches == nil {
		own.branches = list(m["anyOf"])
	}
	own.enum = list(m["enum"])
	own.format, own.pattern = text(m["format"]), text(m["pattern"])
	own.defaultTo, own.example = m["default"], m["example"]
	own.minLength, own.maxLength = number(m["minLength"]), number(m["maxLength"])
	own.minimum, _ = m["minimum"].(json.Number)
	own.readOnly, _ = m["readOnly"].(bool)
	own.writeOnly, _ = m["writeOnly"].(bool)
	own.createOnly, _ = m["createOnly"].(bool)
	own.nullable, _ = m["nullable"].(bool)
	for _, how := range list(m["x-ms-mutability"]) {
		own.settable = append(own.settable, text(how))
	}
	own.readOnly = own.readOnly || slices.Equal(own.settable, []string{"read"})
	// A secret of Azure "must not exist in response". And a value that isn't
	// for reading isn't shown.
	// https://github.com/Azure/autorest/blob/main/docs/extensions/readme.md
	never, _ := m["x-ms-secret"].(bool)
	own.writeOnly = own.writeOnly || never || own.settable != nil && !slices.Contains(own.settable, "read")
	out.add(own)
	return out
}

func (s *shape) add(o *shape) {
	if o.kind != "" {
		s.kind = o.kind
	}
	for k, v := range o.props {
		// Two parts can both have the property. Cloudflare's answers say in one
		// that result is anything, and in the next what it is.
		if had, ok := s.props[k]; ok {
			v = map[string]any{"allOf": []any{had, v}}
		}
		s.props[k] = v
	}
	for k := range o.required {
		s.required[k] = true
	}
	s.closed = s.closed || o.closed
	s.readOnly = s.readOnly || o.readOnly
	s.writeOnly = s.writeOnly || o.writeOnly
	s.createOnly = s.createOnly || o.createOnly
	s.nullable = s.nullable || o.nullable
	if o.values != nil {
		s.values = o.values
	}
	if o.items != nil {
		s.items = o.items
	}
	if o.branches != nil {
		s.branches, s.by = o.branches, o.by
	}
	if o.enum != nil {
		s.enum = o.enum
	}
	if o.format != "" {
		s.format = o.format
	}
	if o.pattern != "" {
		s.pattern = o.pattern
	}
	if o.defaultTo != nil {
		s.defaultTo = o.defaultTo
	}
	if o.example != nil {
		s.example = o.example
	}
	if o.minLength > 0 {
		s.minLength = o.minLength
	}
	if o.maxLength > 0 {
		s.maxLength = o.maxLength
	}
	if o.minimum != "" {
		s.minimum = o.minimum
	}
	if o.settable != nil {
		s.settable = o.settable
	}
}

// with is s and one of its branches in one shape, or nil if one is an object
// and the other isn't.
func (s *Spec) with(sh *shape, branch any) *shape {
	if b := s.shape(branch); b.kind != "" && sh.kind != "" && b.kind != sh.kind {
		return nil
	}
	out := &shape{props: map[string]any{}, required: map[string]bool{}}
	own := *sh
	own.branches = nil
	out.add(&own)
	b := *s.shape(branch)
	b.nullable = b.nullable || sh.nullable
	out.add(&b)
	return out
}

// allProps are the properties of an object, those of its branches included.
func (s *Spec) allProps(v any) map[string]any {
	return s.propsOf(s.shape(v), 0)
}

func (s *Spec) propsOf(sh *shape, depth int) map[string]any {
	out, found := map[string]any{}, map[string][]any{}
	if depth < deepest {
		for _, b := range sh.branches {
			for k, v := range s.propsOf(s.shape(b), depth+1) {
				if !slices.ContainsFunc(found[k], func(had any) bool { return reflect.DeepEqual(had, v) }) {
					found[k] = append(found[k], v)
				}
			}
		}
	}
	for k, of := range found {
		if out[k] = of[0]; len(of) > 1 { // each branch can have something else for it
			out[k] = map[string]any{"anyOf": of}
		}
	}
	for k, v := range sh.props {
		if had, ok := out[k]; ok {
			v = map[string]any{"allOf": []any{had, v}}
		}
		out[k] = v
	}
	return out
}

// smallest is the smallest value that the schema takes in a request: only
// what is required, and nothing that is only for reading.
func (s *Spec) smallest(v any) any { return s.make(s.shape(v), least, 0) }

// fullest is a value with everything that the schema takes in a request.
func (s *Spec) fullest(v any) any { return s.make(s.shape(v), most, 0) }

// full is a value with everything that the schema has for an answer.
func (s *Spec) full(v any) any { return s.make(s.shape(v), shown, 0) }

// extent is how much of a schema a value has.
type extent int

const (
	least extent = iota // what a request needs
	most                // what a request can have
	shown               // what an answer can have
)

// has says whether a value has the property, if it isn't required.
func (e extent) has(p *shape) bool {
	return e == most && !p.readOnly || e == shown && !p.writeOnly
}

// needsHidden says whether an object can't be without something that no answer
// shows. The object is part of the smallest input then: without it the API
// answers with the object all the same, and no change could have it whole.
func (s *Spec) needsHidden(sh *shape, depth int) bool {
	if sh.readOnly || depth > 2 {
		return false
	}
	for _, b := range sh.branches { // a value has the first one
		if one := s.with(sh, b); one != nil {
			return s.needsHidden(one, depth+1)
		}
	}
	for name := range sh.required {
		if p := s.shape(sh.props[name]); sh.props[name] != nil && !p.readOnly && (p.writeOnly || s.needsHidden(p, depth+1)) {
			return true
		}
	}
	return false
}

// usersOwn says whether an element of a list or a map is one that only the user
// makes, because it can't be without something that no answer shows. The API has
// none by itself.
func (s *Spec) usersOwn(element any, e extent) bool {
	return e == shown && element != nil && s.needsHidden(s.shape(element), 0)
}

// make is a value of a shape. in are the shapes that it is inside of. One that is
// in itself for the third time stops there, because a schema for schemas has six
// ways to have another one in it.
func (s *Spec) make(sh *shape, e extent, depth int, in ...*shape) any {
	again := 0
	for _, one := range in {
		if one == sh {
			again++
		}
	}
	in = append(slices.Clone(in), sh)
	deep := depth >= deepest || again > 1
	if len(sh.branches) > 0 && depth < deepest*2 {
		for _, b := range sh.branches {
			if made := s.with(sh, b); made != nil {
				if v := s.make(made, e, depth+1, in...); v != nil {
					return v
				}
			}
		}
	}
	switch sh.kind {
	case "object":
		out := map[string]any{}
		for _, name := range sortedKeys(sh.props) {
			p := s.shape(sh.props[name])
			if s.bare && e != shown && isTag(name) && p.kind == "string" {
				continue // only a read can say it
			}
			if !e.has(p) && (e != least || !sh.required[name] && !s.needsHidden(p, 0) || p.readOnly) || deep && !sh.required[name] || depth >= deepest*2 {
				continue
			}
			if v := s.make(p, e, depth+1, in...); v != nil {
				out[name] = v
			}
		}
		if sh.values != nil && e != least && !s.usersOwn(sh.values, e) && len(out) == 0 && !deep {
			if v := s.make(s.shape(sh.values), e, depth+1, in...); v != nil {
				out["example"] = v
			}
		}
		if e == most && len(sh.props) == 0 && sh.values == nil && !sh.closed {
			out["example"] = "example" // a policy, or anything else
		}
		return out
	case "array":
		// One element, also in a request: an array that is required and may
		// be empty is rare, and an element says more.
		if deep || s.usersOwn(sh.items, e) {
			return []any{}
		}
		if v := s.make(s.shape(sh.items), e, depth+1, in...); v != nil && sh.items != nil {
			return []any{v}
		}
		return []any{}
	case "":
		if sh.enum != nil || sh.example != nil {
			return first(sh)
		}
		return "example"
	}
	return simple(sh)
}

func first(sh *shape) any {
	for _, v := range append(append([]any{sh.defaultTo}, sh.enum...), sh.example) {
		if v != nil {
			return v
		}
	}
	return nil
}

func simple(sh *shape) any {
	if v := first(sh); v != nil && kindFits(sh.kind, v) && (sh.enum != nil || v != "") {
		return v
	}
	switch sh.kind {
	case "boolean":
		return true
	case "integer", "number":
		if sh.minimum != "" {
			return sh.minimum
		}
		return json.Number("1")
	}
	tries := []string{"example"}
	switch sh.format {
	case "uuid":
		tries = []string{"7c9e6679-7425-40de-944b-e07fc1f90ae7"}
	case "date-time":
		tries = []string{"2026-01-02T03:04:05Z"}
	case "date":
		tries = []string{"2026-01-02"}
	case "email":
		tries = []string{"someone@example.com"}
	case "uri", "url":
		tries = []string{"https://example.com/"}
	case "ipv4":
		tries = []string{"192.0.2.1"}
	case "ipv6":
		tries = []string{"2001:db8::1"}
	case "hostname":
		tries = []string{"example.com"}
	case "google-int64", "google-uint64":
		tries = []string{"1"}
	case "google-datetime":
		tries = []string{"2026-01-02T03:04:05Z"}
	case "google-duration":
		tries = []string{"3s"}
	case "byte":
		tries = []string{"ZXhhbXBsZQ=="}
	}
	if re, err := regexp.Compile(sh.pattern); sh.pattern != "" && err == nil {
		tries = append(tries, "example1", "Example-1", "EXAMPLE", "1", "1.0", "1h", "192.0.2.0/24", "example.com", "023e105f4ecef8ad9ca31a8372d0c353", "7c9e6679-7425-40de-944b-e07fc1f90ae7", "https://example.com/", "/example")
		for _, t := range tries {
			if re.MatchString(t) && len(t) >= sh.minLength {
				return t
			}
		}
	}
	v := tries[0]
	for len(v) < sh.minLength {
		v += "e"
	}
	if sh.maxLength > 0 && len(v) > sh.maxLength {
		v = v[:sh.maxLength]
	}
	return v
}

func kindFits(kind string, v any) bool {
	switch v := v.(type) {
	case string:
		return kind == "string" || kind == ""
	case bool:
		return kind == "boolean" || kind == ""
	case json.Number:
		return kind == "number" || kind == "" || kind == "integer" && whole64(v)
	case map[string]any:
		return kind == "object" || kind == ""
	case []any:
		return kind == "array" || kind == ""
	}
	return false
}

func whole64(n json.Number) bool {
	if _, err := n.Int64(); err == nil {
		return true
	}
	f, err := n.Float64()
	return err == nil && f == float64(int64(f))
}

func number(v any) int {
	n, _ := v.(json.Number)
	i, _ := n.Int64()
	return int(i)
}

// complaint is one thing that is wrong with a value.
type complaint struct {
	reason Reason
	text   string
}

// check is weigh for a value that isn't a request. An answer has properties
// that are only for reading.
func (s *Standin) check(sh *shape, v any, at string, depth int) (kept any, wrong []complaint) {
	kept, wrong = s.weigh(sh, v, at, depth)
	return kept, slices.DeleteFunc(wrong, func(c complaint) bool { return c.reason == ReadOnly })
}

// weigh compares a value in a request with its schema and returns what the
// API keeps of it. A property that is only for reading is wrong in a request.
// OpenAPI has it that they "SHOULD NOT be sent". A property that the schema
// doesn't have is refused if the schema is closed, and otherwise dropped,
// which is what a schema without additionalProperties means and what real
// servers do. Patterns, lengths and limits are not checked, because the
// values in a test are made up.
func (s *Standin) weigh(sh *shape, v any, at string, depth int) (kept any, wrong []complaint) {
	if v == nil {
		// The Kubernetes server decodes with Go's rules, where "the JSON null
		// value has no effect" on a field (the documentation of
		// encoding/json). Elsewhere null is a value like any other, and the
		// schema says whether it is allowed.
		if s.merging {
			return nil, nil
		}
		if sh.nullable || sh.kind == "" || s.nullIsUnset || s.Forgive[Null] {
			return nil, nil
		}
		return nil, []complaint{{Null, fmt.Sprintf("%s is null, and it must be %s", at, sh.kind)}}
	}
	if len(sh.branches) > 0 && depth < deepest*2 {
		tried := false
		for _, b := range sh.branches {
			one := s.spec.with(sh, b)
			if one == nil {
				continue
			}
			k, w := s.weigh(one, v, at, depth+1)
			if !tried || len(w) < len(wrong) {
				kept, wrong, tried = k, w, true
			} else if had, new := asMap(kept), asMap(k); len(w) == 0 && had != nil && new != nil {
				kept = merge(had, new, false) // it is one of each, and none of them loses anything
			}
		}
		if tried {
			return kept, wrong
		}
	}
	if !kindFits(sh.kind, v) {
		return nil, []complaint{{Value, fmt.Sprintf("%s is %s, and it must be %s", at, kindOf(v), sh.kind)}}
	}
	switch v := v.(type) {
	case map[string]any:
		if sh.kind == "" {
			return v, nil
		}
		return s.checkObject(sh, v, at, depth)
	case []any:
		defer func(was bool) { s.merging = was }(s.merging)
		s.merging = false // a list in a merge patch is the new list
		out := make([]any, 0, len(v))
		for i, e := range v {
			k, w := s.weigh(s.spec.shape(sh.items), e, fmt.Sprintf("%s[%d]", at, i), depth+1)
			out, wrong = append(out, k), append(wrong, w...)
		}
		return out, wrong
	}
	if t, ok := v.(string); ok && (sh.format == "google-int64" || sh.format == "google-uint64") {
		if _, err := json.Number(t).Int64(); err != nil {
			return v, []complaint{{Value, fmt.Sprintf("%s is %q, and it must be a number", at, t)}}
		}
	}
	if sh.enum != nil {
		for _, e := range sh.enum {
			if fmt.Sprint(e) == fmt.Sprint(v) {
				return v, nil
			}
		}
		return v, []complaint{{Value, fmt.Sprintf("%s is %v, which is none of its values", at, v)}}
	}
	return v, nil
}

func (s *Standin) checkObject(sh *shape, v map[string]any, at string, depth int) (any, []complaint) {
	out := map[string]any{}
	var wrong []complaint
	other := map[string]string{} // the right name by the one that was sent
	for _, name := range sortedKeys(v) {
		prop, ok := sh.props[name]
		as := name
		if !ok {
			for _, p := range sortedKeys(sh.props) {
				if _, sent := v[p]; !sent && Letters(p) == Letters(name) {
					other[p] = name
					if s.Forgive[Names] {
						prop, as, ok = sh.props[p], p, true
					}
				}
			}
		}
		here := strings.TrimPrefix(at+"."+as, ".")
		switch {
		case ok:
			p := s.spec.shape(prop)
			if p.readOnly {
				wrong = append(wrong, complaint{ReadOnly, here + " is only for reading"})
				continue
			}
			k, w := s.weigh(p, v[name], here, depth+1)
			if wrong = append(wrong, w...); k != nil || v[name] == nil && (p.nullable || s.merging) {
				out[as] = k
			}
		case sh.values != nil || len(sh.props) == 0 && !sh.closed:
			k, w := s.weigh(s.spec.shape(sh.values), v[name], here, depth+1)
			out[name], wrong = k, append(wrong, w...)
		case s.Forgive[ID] && Letters(name) == Letters(s.adoptAs):
			// There is an ID in the body only because the client made one up.
		case sh.closed && !s.Forgive[Unknown]:
			reason, hint := Unknown, ""
			for right, sent := range other {
				if sent == name {
					reason, hint = Names, ", only "+right
				}
			}
			wrong = append(wrong, complaint{reason, fmt.Sprintf("%s is not a property here%s", here, hint)})
		}
	}
	for _, name := range sortedKeys(sh.required) {
		if _, ok := out[name]; ok || sh.props[name] == nil || s.spec.shape(sh.props[name]).readOnly {
			continue
		}
		if sent, ok := v[name]; ok && sent != nil {
			continue // it was wrong, and that is said already
		}
		here := strings.TrimPrefix(at+"."+name, ".")
		if sent, ok := other[name]; ok {
			wrong = append(wrong, complaint{Names, fmt.Sprintf("%s is required, and %s came instead", here, sent)})
		} else {
			wrong = append(wrong, complaint{Missing, here + " is required"})
		}
	}
	return out, wrong
}

func kindOf(v any) string {
	switch v.(type) {
	case string:
		return "a string"
	case bool:
		return "a boolean"
	case json.Number:
		return "a number"
	case []any:
		return "an array"
	}
	return "an object"
}
