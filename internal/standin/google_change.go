package standin

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

// This file is how the stand-in for Google takes a change. What a document leaves
// open is from the guide (https://google.aip.dev/134) and from the comments in
// google/protobuf/field_mask.proto.

// The descriptions say how a PATCH without a mask is read: "using PATCH method
// and supports JSON Merge Patch format", "This method supports patch semantics".
// A few have a PATCH that isn't one.
var (
	saysMerge = regexp.MustCompile(`(?i)merge\s+patch|patch\s+semantics|partial(ly)?\s+(update|modif)`)
	saysWhole = regexp.MustCompile(`(?i)overwrites the existing|full overwrite|and replaces it|all fields must be set|existing fields will be overwritten`)
)

func (o *operation) says(what *regexp.Regexp) bool {
	if what.MatchString(text(o.raw["description"])) {
		return true
	}
	return slices.ContainsFunc(o.params, func(p param) bool { return what.MatchString(text(asMap(p.schema)["description"])) })
}

// saysNulls is that a null takes something out of a thing. In a JSON merge patch it
// does. The APIs made of protocol buffers read a null as a field that isn't there.
func (s *Spec) saysNulls(o *operation) bool {
	if o.method != "PATCH" || s.maskOf(o).name != "" {
		return false
	}
	return o.says(saysMerge) || !strings.Contains(text(o.raw["path"]), "{+")
}

// mask is where a change has the paths of what it is about.
type mask struct {
	name   string
	inBody bool
}

func (s *Spec) maskOf(o *operation) mask {
	is := func(name string) bool {
		return name == "updateMask" || strings.HasSuffix(name, "FieldMask") || name == "fieldMask"
	}
	for _, p := range o.params {
		if p.in == "query" && is(p.name) {
			return mask{p.name, false}
		}
	}
	for name := range s.allProps(s.wholeBody(o)) {
		if is(name) {
			return mask{name, true}
		}
	}
	return mask{}
}

// holds is the property of a request that has the thing in it, or "" if the
// request is the thing. of is what is in it: the thing, or a part that the paths of
// the mask begin in.
func (s *Spec) holds(o *operation, r *resource) (name string, of any) {
	body := s.wholeBody(o)
	if ref(body) == ref(r.thing) {
		return "", body
	}
	var rest []string
	for _, name := range sortedKeys(s.allProps(body)) {
		p := s.allProps(body)[name]
		if refersTo(p, ref(r.thing)) {
			return name, p
		}
		if name != s.maskOf(o).name {
			rest = append(rest, name)
		}
	}
	if len(rest) == 1 && s.maskOf(o).inBody {
		return rest[0], s.allProps(body)[rest[0]]
	}
	return "", body
}

// partly takes the complaints away that are none for a change with a mask: an
// object in it doesn't have to be whole, only what a path is for.
func (s *Standin) partly(o *operation, of *resource, query url.Values, sent map[string]any, wrong []complaint) []complaint {
	// An annotation says which method wants a property, and that is the create.
	wrong = slices.DeleteFunc(wrong, func(c complaint) bool {
		if c.reason != Missing || !strings.HasSuffix(c.text, " is required") {
			return false
		}
		schema := s.spec.wholeBody(o)
		for step := range strings.SplitSeq(strings.TrimSuffix(c.text, " is required"), ".") {
			schema = s.spec.allProps(schema)[step]
		}
		p := asMap(schema)
		ids := list(asMap(p["annotations"])["required"])
		return len(ids) > 0 && !slices.Contains(ids, o.raw["id"]) && !saysRequired.MatchString(strings.TrimSpace(text(p["description"])))
	})
	m := s.spec.maskOf(o)
	if m.name == "" {
		return wrong
	}
	paths, in := query.Get(m.name), ""
	if m.inBody {
		paths = text(sent[m.name])
		in, _ = s.spec.holds(o, of)
	}
	return slices.DeleteFunc(wrong, func(c complaint) bool {
		at := strings.TrimPrefix(strings.TrimSuffix(c.text, " is required"), in+".")
		return c.reason == Missing && at != in && !slices.ContainsFunc(strings.Split(paths, ","), func(p string) bool { return strings.HasPrefix(at, p+".") })
	})
}

// changeGoogle makes a change, or says what is wrong with the request. The thing is
// as it was then.
func (s *Standin) changeGoogle(o *operation, t *oneOfGoogle, query url.Values, match string, body map[string]any) (int, Reason, string) {
	if status, text := s.outdated(o, t, query, match, body); status != 0 {
		return status, Header, text
	}
	takes := t.of.takes
	if parts := s.spec.oneByOne(o, t.of); parts != nil {
		return s.changePart(o, t, body, parts)
	}
	in, schema := s.spec.holds(o, t.of)
	sent := body
	if in != "" {
		if sent = asMap(body[in]); sent == nil {
			sent = map[string]any{}
		}
	}
	sent = asMap(clone(sent))
	unstamp(sent)
	base := func(m map[string]any) map[string]any { return m }
	inner := ref(schema) != ref(t.of.thing) && in != "" // a part of it, under its own name
	if inner {
		base = func(m map[string]any) map[string]any { return asMap(m[in]) }
	}

	next := asMap(clone(t.body))
	if next == nil {
		next = map[string]any{}
	}
	var gone map[string]any // what the change takes out, with nil
	switch m := s.spec.maskOf(o); {
	case m.name != "":
		paths := query.Get(m.name)
		if m.inBody {
			paths = text(body[m.name])
		}
		if paths == "" {
			return 400, Query, m.name + " isn't there, and then the API takes the empty values in the body for ones that nobody meant"
		}
		gone = map[string]any{}
		left := asMap(clone(sent))
		to := base(next)
		if to == nil {
			to = map[string]any{}
			next[in] = to
		}
		for _, path := range strings.Split(paths, ",") {
			at := strings.Split(path, ".")
			if reason, text := s.inMask(schema, at); reason != "" {
				return 400, reason, text
			}
			v := valueAt(sent, at)
			if v == nil {
				if s.needed(schema, at) {
					return 400, Missing, path + " is required, and the mask takes it out"
				}
				if valueAt(to, at) != nil {
					drop(to, at)
				}
				put(gone, at, nil)
				continue
			}
			put(to, at, v)
			drop(left, at)
		}
		delete(left, "name")
		for _, name := range inPlus.FindAllStringSubmatch(text(o.raw["path"]), -1) {
			delete(left, name[1]) // {+resourceName} is in the path, and has its value from there
		}
		if rest := said(left, nil); len(rest) > 0 {
			return 400, Unsent, strings.Join(rest, ", ") + " is in the body and not in " + m.name + ", so nothing becomes of it"
		}
	case o.method == "PUT" || o.says(saysWhole):
		next = sent
	default:
		if inner {
			next[in] = patched(base(next), sent, s.spec.saysNulls(o))
		} else {
			next = patched(next, sent, s.spec.saysNulls(o))
		}
		gone = sent
	}

	was := s.shownGoogle(t)
	if t.of.whole && next["name"] != nil && next["name"] == was["name"] {
		next["name"] = t.body["name"] // the whole path of the same thing
		if next["name"] == nil {
			delete(next, "name")
		}
	}
	if only := s.spec.onlyThese(o, t.of); only != nil && !inner {
		for _, name := range sortedKeys(next) {
			now := t.body[name]
			if now == nil {
				now = was[name]
			}
			if !begins(only, name) && !sameJSON(next[name], now) && s.spec.allProps(t.of.thing)[name] != nil && name != "name" {
				return 400, Fixed, fmt.Sprintf("%s can't be changed with this method, only %v", name, only)
			}
		}
	}
	if at := s.fixedIn([]any{takes, t.of.thing, s.spec.wholeBody(o)}, was, t.body, next, sent); at != nil {
		return 400, Fixed, strings.Join(at, ".") + " is immutable"
	}
	if o.method != "PUT" && !o.says(saysWhole) || t.out != nil {
		t.out = taken(t.body, next, gone, t.out)
	} else {
		t.out = taken(t.body, next, nil, nil)
	}
	t.body = next
	return 0, "", ""
}

// patched is a thing after a PATCH without a mask. One that isn't a JSON merge patch
// has "an implied field mask equivalent to all fields that are populated": what is in
// it takes the place of all that was there, and a null says nothing.
func patched(old, change map[string]any, nulls bool) map[string]any {
	if nulls {
		return merge(old, change, true)
	}
	out := maps.Clone(old)
	if out == nil {
		out = map[string]any{}
	}
	for k, v := range change {
		if v != nil {
			out[k] = v
		}
	}
	return out
}

// inMask says what is wrong with a path of a mask. It has the names as they are in
// JSON, and "a repeated field is not allowed except at the last position". A key of
// a map isn't a field either.
func (s *Standin) inMask(schema any, path []string) (Reason, string) {
	whole := strings.Join(path, ".")
	for i, name := range path {
		sh := s.spec.shape(schema)
		if i > 0 && (sh.kind == "array" || sh.values != nil) {
			return Unknown, whole + " goes into a list or a map, and a mask can't"
		}
		props := s.spec.allProps(schema)
		if props[name] == nil {
			for other := range props {
				if Letters(other) == Letters(name) {
					return Names, whole + " isn't how the API writes " + other
				}
			}
			return Unknown, whole + " is in the mask, and there is no such field"
		}
		if schema = props[name]; s.spec.shape(schema).readOnly {
			return ReadOnly, whole + " is in the mask, and only the API sets it"
		}
	}
	return "", ""
}

// needed is that the object around the last name of a path can't be without it.
func (s *Standin) needed(schema any, path []string) bool {
	for _, name := range path[:len(path)-1] {
		schema = s.spec.allProps(schema)[name]
	}
	return s.spec.shape(schema).required[path[len(path)-1]]
}

func drop(m map[string]any, path []string) {
	for _, name := range path[:len(path)-1] {
		if m = asMap(m[name]); m == nil {
			return
		}
	}
	delete(m, path[len(path)-1])
}

// said are the paths of the values in v.
func said(v any, at []string) []string {
	m, ok := v.(map[string]any)
	if !ok {
		return []string{strings.Join(at, ".")}
	}
	var out []string
	for _, name := range sortedKeys(m) {
		out = append(out, said(m[name], append(slices.Clone(at), name))...)
	}
	return out
}

func sameJSON(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

// isTag is that a property says which state of a thing somebody has seen.
func isTag(name string) bool {
	return name == "etag" || strings.HasSuffix(strings.ToLower(name), "fingerprint") && name != "sha1Fingerprint" || name == "settingsVersion" || name == "metageneration"
}

// stamp puts the tags of a thing into what a read shows of it.
func (s *Standin) stamp(out map[string]any, schema any, t *thing, depth int) {
	props := s.spec.allProps(schema)
	for name, p := range props {
		sh := s.spec.shape(p)
		if isTag(name) && sh.kind == "string" && name != "metageneration" {
			if depth > 0 && out[name] == nil {
				continue
			}
			out[name] = t.etag()
			if strings.HasPrefix(sh.format, "google-") {
				out[name] = fmt.Sprint(t.writes)
			}
		} else if in := asMap(out[name]); in != nil && depth < 3 && sh.values == nil {
			s.stamp(in, p, t, depth+1)
		}
	}
	if depth == 0 && props["metageneration"] != nil {
		out["metageneration"] = fmt.Sprint(t.writes + 1)
	}
}

func unstamp(m map[string]any) {
	for name, v := range m {
		if isTag(name) {
			delete(m, name)
		} else if in := asMap(v); in != nil {
			unstamp(in)
		}
	}
}

// outdated is what an API answers if a change is about a state that the thing
// doesn't have any more, and what this one answers if a change doesn't say which
// state it is about although the API takes that.
func (s *Standin) outdated(o *operation, t *oneOfGoogle, query url.Values, match string, body map[string]any) (int, string) {
	now := s.shownGoogle(t)
	wrong := func(name string, is any) (int, string) {
		text := fmt.Sprintf("The %s is %v, and the request has another one. The resource was changed meanwhile", name, is)
		if s.spec.shape(o.answer).props["targetLink"] != nil {
			return 412, "conditionNotMet: " + text
		}
		return 409, "ABORTED: " + text
	}
	told := false
	for q, name := range map[string]string{"etag": "etag", "ifMetagenerationMatch": "metageneration"} {
		if v := query.Get(q); v != "" {
			if told = true; v != fmt.Sprint(now[name]) {
				return wrong(name, now[name])
			}
		}
	}
	if match != "" {
		if told = true; match != fmt.Sprint(now["etag"]) {
			return 412, "Precondition Failed"
		}
	}
	in, schema := s.spec.holds(o, t.of)
	sent := body
	if in != "" {
		sent = asMap(body[in])
	}
	if ref(schema) != ref(t.of.thing) {
		if e := text(sent["etag"]); e != "" && e != fmt.Sprint(now["etag"]) {
			return wrong("etag", now["etag"])
		} else if e == "" && s.spec.canSay(schema, "etag") && now["etag"] != nil {
			return 400, "the request has a place for the etag, and it isn't there"
		}
		return 0, ""
	}
	var walk func(sent, now map[string]any, schema any, top bool) (int, string)
	walk = func(sent, now map[string]any, schema any, top bool) (int, string) {
		for _, name := range sortedKeys(s.spec.allProps(schema)) {
			p := s.spec.allProps(schema)[name]
			sh := s.spec.shape(p)
			switch {
			case isTag(name) && name != "metageneration" && sh.kind == "string" && !sh.readOnly && now[name] != nil:
				if sent[name] != nil {
					if fmt.Sprint(sent[name]) != fmt.Sprint(now[name]) {
						return wrong(name, now[name])
					}
				} else if !told && (name != "labelFingerprint" || has(sent, []string{"labels"})) {
					return 400, "the request has a place for " + name + ", and it isn't there"
				}
			case asMap(sent[name]) != nil && asMap(now[name]) != nil && sh.values == nil:
				if status, text := walk(asMap(sent[name]), asMap(now[name]), p, false); status != 0 {
					return status, text
				}
			}
		}
		return 0, ""
	}
	return walk(sent, now, schema, true)
}

// onlyThese are the properties that a change takes, if the document says it in
// words: "Only family, description, deprecation status can be modified". nil is that
// it doesn't.
func (s *Spec) onlyThese(o *operation, r *resource) [][]string {
	said := []string{text(o.raw["description"])}
	for _, p := range o.params {
		said = append(said, text(asMap(p.schema)["description"]))
	}
	for name, p := range s.allProps(s.wholeBody(o)) {
		if name == s.maskOf(o).name {
			said = append(said, text(asMap(p)["description"]))
		}
	}
	props := s.allProps(r.thing)
	var only, not [][]string
	for _, all := range said {
		for _, one := range sentences.Split(strings.Join(strings.Fields(all), " "), -1) {
			var named [][]string
			for _, quoted := range inTicks.FindAllStringSubmatch(one, -1) {
				if path := strings.Split(quoted[1], "."); len(path) > 1 && s.knows(r.thing, path) {
					named = append(named, path)
				}
			}
			for _, name := range sortedKeys(props) {
				if slices.ContainsFunc(named, func(p []string) bool { return p[0] == name }) {
					continue
				}
				if spoken := strings.Join(words(name), "[_ ]?"); regexp.MustCompile(`(?i)\b(the )?`+spoken+`\b`).MatchString(one) || name == "deprecated" && strings.Contains(one, "deprecation status") {
					named = append(named, []string{name})
				}
			}
			switch {
			case limits.MatchString(one):
				only = append(only, named...)
			case forbids.MatchString(one):
				not = append(not, named...)
			}
		}
	}
	if only == nil && not != nil {
		for name := range props {
			if !begins(not, name) {
				only = append(only, []string{name})
			}
		}
	}
	return only
}

func begins(paths [][]string, name string) bool {
	return slices.ContainsFunc(paths, func(p []string) bool { return p[0] == name })
}

func (s *Spec) kindAt(schema any, path []string) string {
	for _, name := range path {
		schema = s.allProps(schema)[name]
	}
	return s.shape(schema).kind
}

// knows is that a schema has something at a path.
func (s *Spec) knows(schema any, path []string) bool {
	for _, name := range path {
		if schema = s.allProps(schema)[name]; schema == nil {
			return false
		}
	}
	return true
}

var (
	inPlus    = regexp.MustCompile(`\{\+(\w+)\}`)
	inTicks   = regexp.MustCompile("`([\\w.]+)`")
	sentences = regexp.MustCompile(`\. `)
	limits    = regexp.MustCompile(`(?i)^only .* can (be )?(modified|updated|changed)|^only .* (is|are) (allowed|supported) to be updated|^only updates to .* honored|only (supported|update-able) fields|the only (allowable value|field you can)|you can update only|can only patch the`)
	forbids   = regexp.MustCompile("(?i)^this (method )?cannot be used to|^you can't update|contact's email address cannot|^the `?name`?, .* cannot be updated|`token` field cannot be updated")
)

// place is where a thing has what a request of GKE has a word for.
type place struct {
	at   []string
	wrap string // the property inside the word that has it
}

// oneByOne is the places of all that a request for a cluster or a node pool can
// change. "Exactly one update can be applied to a cluster with each request, so at
// most one field can be provided." It is nil for every other API.
func (s *Spec) oneByOne(o *operation, r *resource) map[string]place {
	schema := s.gkeUpdate(o)
	if schema == nil {
		return nil
	}
	if known, ok := s.spots.Load(o); ok {
		return known.(map[string]place)
	}
	out := map[string]place{}
	defer s.spots.Store(o, out)
	for name, p := range s.allProps(schema) {
		if name == "etag" || name == "name" || strings.HasPrefix(text(asMap(p)["description"]), "Deprecated. The") {
			continue
		}
		looks := strings.TrimPrefix(name, "desired")
		if known := inGKE[name]; known != "" {
			looks = known
		}
		if at, wrap := s.findIn(r.thing, Letters(looks), p, 0); at != nil {
			out[name] = place{at, wrap}
		}
	}
	return out
}

// gkeUpdate is the schema that has the things to change in the request of GKE.
func (s *Spec) gkeUpdate(o *operation) any {
	props := s.allProps(s.wholeBody(o))
	if props["nodeVersion"] != nil && props["imageType"] != nil {
		return s.wholeBody(o)
	}
	if in := props["update"]; in != nil && s.allProps(in)["desiredReleaseChannel"] != nil {
		return in
	}
	return nil
}

// inGKE has the other names of what a request of GKE can't call as the thing does.
var inGKE = map[string]string{
	"desiredClusterAutoscaling":                    "autoscaling",
	"desiredK8sBetaApis":                           "enableK8sBetaApis",
	"desiredIntraNodeVisibilityConfig":             "enableIntraNodeVisibility",
	"desiredL4ilbSubsettingConfig":                 "enableL4ilbSubsetting",
	"desiredAdditionalIpRangesConfig":              "additionalIpRangesConfigs",
	"desiredEnterpriseConfig":                      "desiredTier",
	"desiredAutopilotClusterPolicyConfig":          "clusterPolicyConfig",
	"desiredAutopilotWorkloadPolicyConfig":         "workloadPolicyConfig",
	"desiredNodePoolAutoConfigKubeletConfig":       "nodePoolAutoConfig.nodeKubeletConfig",
	"desiredNodePoolAutoConfigNetworkTags":         "nodePoolAutoConfig.networkTags",
	"desiredNodePoolAutoConfigResourceManagerTags": "nodePoolAutoConfig.resourceManagerTags",
	"desiredNodePoolLoggingConfig":                 "nodePoolDefaults.nodeConfigDefaults.loggingConfig",
	"nodeVersion":                                  "version",
	"nodeNetworkConfig":                            "networkConfig",
}

// findIn looks for the place with a name in a thing, the least deep one first.
func (s *Spec) findIn(thing any, name string, takes any, depth int) ([]string, string) {
	type spot struct {
		at     []string
		schema any
	}
	level := []spot{{nil, thing}}
	for range 4 {
		var next []spot
		for _, in := range level {
			for _, n := range sortedKeys(s.allProps(in.schema)) {
				p := s.allProps(in.schema)[n]
				here := append(slices.Clone(in.at), n)
				sh, want := s.shape(p), s.shape(takes)
				if sh.readOnly || n == "nodePools" || n == "nodeConfig" {
					continue
				}
				if path := Letters(strings.Join(here, "")); path == name || Letters(n) == name {
					if refers(p) == refers(takes) && sh.kind == want.kind || sh.kind != "object" && want.kind != "object" && sh.kind != "array" && want.kind != "array" {
						return here, ""
					}
					if inner := s.allProps(takes); len(inner) == 1 {
						return here, sortedKeys(inner)[0]
					}
				}
				next = append(next, spot{here, p})
			}
		}
		level = next
	}
	return nil, ""
}

func refers(v any) string {
	m := asMap(v)
	if r := text(m["$ref"]); r != "" {
		return r
	}
	for _, p := range list(m["allOf"]) {
		if r := ref(p); r != "" {
			return r
		}
	}
	return ""
}

// changePart is a change of GKE.
func (s *Standin) changePart(o *operation, t *oneOfGoogle, body map[string]any, parts map[string]place) (int, Reason, string) {
	sent := body
	if ref(s.spec.gkeUpdate(o)) != ref(s.spec.wholeBody(o)) {
		sent = asMap(body["update"])
	}
	now := s.shownGoogle(t)
	next := asMap(clone(t.body))
	var changed []string
	for _, name := range sortedKeys(sent) {
		if name == "etag" || name == "name" {
			continue
		}
		at, ok := parts[name]
		if !ok {
			return 501, Other, "this stand-in doesn't know what " + name + " changes"
		}
		v := sent[name]
		if at.wrap != "" {
			v = asMap(v)[at.wrap]
		}
		if text, ok := v.(string); ok && s.spec.kindAt(t.of.thing, at.at) == "integer" {
			v = json.Number(text) // the size of a disk is a text here
		}
		if had := valueAt(now, at.at); sameJSON(had, v) || fmt.Sprint(had) == fmt.Sprint(v) {
			continue
		}
		changed = append(changed, name)
		if v == nil {
			drop(next, at.at)
			if t.out == nil {
				t.out = map[string]any{}
			}
			put(t.out, at.at, nil)
		} else {
			put(next, at.at, v)
			drop(t.out, at.at)
		}
	}
	if len(changed) != 1 {
		return 400, Other, fmt.Sprintf("Exactly one update can be applied with each request, and this one has %d: %s", len(changed), strings.Join(changed, ", "))
	}
	t.body = next
	return 0, "", ""
}

// changingGoogle is changing for a thing of Google.
func (s *Standin) changingGoogle(read string) (*changing, Reason) {
	r := s.spec.resourceAt(read)
	if len(r.change) == 0 {
		return nil, Path
	}
	out := &changing{created: r.takes, marks: []any{r.takes, r.thing}, get: r.get, beside: map[string][]string{}, where: map[string]bool{}}
	for _, o := range r.change {
		if o.method == "PUT" && slices.ContainsFunc(r.change, func(p *operation) bool { return p.method == "PATCH" }) {
			continue
		}
		in, body := s.spec.holds(o, r)
		if parts := s.spec.oneByOne(o, r); parts != nil {
			body = s.spec.cut(r.thing, slices.Collect(func(yield func([]string) bool) {
				for _, p := range parts {
					if !yield(p.at) {
						return
					}
				}
			}))
		} else if only := s.spec.onlyThese(o, r); only != nil {
			body = s.spec.cut(body, only)
		} else if in != "" && ref(body) != ref(r.thing) {
			body = map[string]any{"type": "object", "properties": map[string]any{in: body}}
		}
		out.bodies = append(out.bodies, body)
		out.marks = append(out.marks, body)
	}
	if r.giver == ByBody {
		out.who.inBody = strings.Split(r.inBody, ".")
		if len(out.who.inBody) > 1 {
			for name := range s.spec.allProps(s.spec.allProps(r.takes)[out.who.inBody[0]]) {
				if slices.ContainsFunc(r.item.names(), func(p string) bool { return alike(p, name) }) {
					out.beside[name] = []string{out.who.inBody[0], name} // the project of a dataset
				}
			}
		}
	}
	if out.id = s.spec.idIn(r); r.whole {
		out.id = []string{"name"}
	}
	names := inBraces.FindAllString(read, -1)
	for _, name := range names {
		out.where[Letters(strings.Trim(name, "{}"))] = true
	}
	return out, ""
}

// cut is a schema with nothing in it but what is at some paths.
func (s *Spec) cut(schema any, paths [][]string) any {
	props, deeper := map[string]any{}, map[string][][]string{}
	for _, path := range paths {
		if len(path) == 1 {
			props[path[0]] = s.allProps(schema)[path[0]]
		} else {
			deeper[path[0]] = append(deeper[path[0]], path[1:])
		}
	}
	for name, in := range deeper {
		if props[name] == nil {
			props[name] = s.cut(s.allProps(schema)[name], in)
		}
	}
	maps.DeleteFunc(props, func(_ string, p any) bool { return p == nil })
	return map[string]any{"type": "object", "properties": props}
}
