// Package standin is a stand-in for the API behind a provider, made from
// nothing but the spec that a published snapshot carries. It is strict: it
// takes what the spec has and refuses the rest, so that a test can say what
// the real API would have said.
//
// It reads the spec on its own. It must not import resourcemap, schema,
// openapi, dynserver, wire or anything else of this repository: if it asked
// the code under test which parameter is the ID, both would be wrong in the
// same way and the test would pass. TestStandsAlone holds that.
package standin

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"unicode"
)

// Spec is an OpenAPI 3 document, read as plain JSON.
type Spec struct {
	doc    map[string]any
	routes []*route
	shapes map[string]*shape // by reference
	// kindsOf has the kinds of each schema with a discriminator, by reference.
	kindsOf map[string][]aKind
	fold    bool // paths are the same in any case
	// marked is that the schema says of each property whether a change can have
	// it. Without that a name like an ID is reason enough to leave it alone.
	marked bool
	// bare is that this is an API of Google, where an answer is always the thing
	// itself. resources has its things by where they are read, and of by their
	// operations.
	bare      bool
	resources map[*route]*resource
	of        map[*operation]*resource
	// guarded has the two methods of each policy. See policy.go.
	guarded map[*operation]*guard
	spots   sync.Map // what oneByOne found, by operation
}

// route is one path of the spec with its operations.
type route struct {
	template string
	parts    []string
	ops      map[string]*operation // by method, in capitals
	raw      map[string]bool       // the parameters that go into it as they are
}

type operation struct {
	method string
	route  *route
	raw    map[string]any
	// params are the parameters of the path and of the operation.
	params []param
	// bodies has the schema of the body for each media type. It is empty if
	// the operation takes none.
	bodies       map[string]any
	bodyRequired bool
	// status and answer are what the operation answers with when it worked.
	// answer is nil if the spec has no JSON there.
	status int
	answer any
	// goesOn says that the work isn't done when the answer comes.
	partial bool // the body is a part of the thing, and nothing in it is required
	merges  bool // the body is a JSON merge patch, and a null in it takes something out
	goesOn  bool
	asks    progress
}

// progress is how one finds out that the work of an operation is done.
type progress int

const (
	byNothing  progress = iota // only the thing shows it, as it is or not there
	byStatus                   // an address with a document that has a status
	byLocation                 // an address that answers 202 until it is done
	byState                    // the provisioningState of the thing
)

type param struct {
	name, in string
	required bool
	raw      bool // the value goes into the path as it is, slashes included
	schema   any
}

// Read reads the raw_spec of an OpenAPI member.
func Read(raw []byte) (*Spec, error) {
	s := &Spec{shapes: map[string]*shape{}}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&s.doc); err != nil {
		return nil, fmt.Errorf("read spec: %w", err)
	}
	// Azure Resource Manager compares the names in a path without regard to
	// case: https://learn.microsoft.com/azure/azure-resource-manager/management/resource-name-rules
	servers, _ := json.Marshal(s.doc["servers"])
	s.fold = strings.Contains(string(servers), "management.azure.com")

	paths, _ := s.doc["paths"].(map[string]any)
	for _, template := range sortedKeys(paths) {
		item := s.follow(paths[template])
		r := &route{template: template, parts: split(template), ops: map[string]*operation{}, raw: map[string]bool{}}
		for _, method := range []string{"GET", "PUT", "POST", "PATCH", "DELETE"} {
			if op := s.follow(item[strings.ToLower(method)]); op != nil {
				r.ops[method] = s.operation(r, method, item, op)
			}
		}
		s.routes = append(s.routes, r)
	}
	annotateServer(asMap(asMap(s.doc["components"])["schemas"]))
	if bytes.Contains(raw, []byte(`"x-kubernetes-action"`)) {
		s.annotateKubernetes()
	}
	return s, nil
}

func (s *Spec) operation(r *route, method string, item, op map[string]any) *operation {
	o := &operation{method: method, route: r, raw: op, bodies: map[string]any{}}
	at := map[string]int{}
	for _, from := range []any{item["parameters"], op["parameters"]} {
		for _, v := range list(from) {
			m := s.follow(v)
			p := param{name: text(m["name"]), in: text(m["in"]), schema: m["schema"]}
			p.required, _ = m["required"].(bool)
			p.raw, _ = m["x-ms-skip-url-encoding"].(bool)
			r.raw[p.name] = r.raw[p.name] || p.raw
			if i, ok := at[p.in+" "+p.name]; ok {
				o.params[i] = p
				continue
			}
			at[p.in+" "+p.name] = len(o.params)
			o.params = append(o.params, p)
		}
	}

	body := s.follow(op["requestBody"])
	o.bodyRequired, _ = body["required"].(bool)
	content, _ := body["content"].(map[string]any)
	for media, v := range content {
		o.bodies[strings.ToLower(media)] = s.follow(v)["schema"]
	}
	// The published Kubernetes snapshot has "*/*" for every body. The spec
	// that it was made from names the types of a PATCH, and application/json
	// isn't one of them (the "consumes" of patchCoreV1NamespacedConfigMap in
	// https://raw.githubusercontent.com/kubernetes/kubernetes/release-1.37/api/openapi-spec/swagger.json).
	// A real server answers 415 to the others. The schema of the body says
	// nothing, and a merge patch is a part of what a PUT takes.
	if text(op["x-kubernetes-action"]) == "patch" {
		if schema, ok := o.bodies["*/*"]; ok {
			put, _ := s.follow(s.follow(item["put"])["requestBody"])["content"].(map[string]any)
			for _, v := range put {
				schema = s.follow(v)["schema"]
			}
			o.partial, o.bodies = true, map[string]any{}
			for _, media := range []string{"application/json-patch+json", "application/merge-patch+json", "application/strategic-merge-patch+json"} {
				o.bodies[media] = schema
			}
		}
	}

	// Azure Resource Manager has a merge patch for every PATCH, whatever the
	// spec says of its type. "DO create and update resources using PATCH with
	// JSON Merge Patch", and "A field with a value of null instructs the
	// service to delete the field. If the field cannot be deleted, then return
	// 400-BadRequest":
	// https://github.com/microsoft/api-guidelines/blob/vNext/azure/Guidelines.md
	o.merges = method == "PATCH" && (s.fold || o.partial)

	responses, _ := op["responses"].(map[string]any)
	var good []string
	for code := range responses {
		if strings.HasPrefix(code, "2") {
			good = append(good, code)
		}
	}
	sort.Strings(good)
	// A create answers 201 if the spec has it, and everything else the lowest.
	if i := slices.Index(good, "201"); i > 0 && (method == "POST" || method == "PUT") {
		good[0], good[i] = good[i], good[0]
	}
	for _, code := range good {
		if a := s.jsonOf(responses[code]); a != nil || o.status == 0 {
			fmt.Sscan(strings.ReplaceAll(strings.ToUpper(code), "X", "0"), &o.status)
			if o.answer = a; a != nil {
				break
			}
		}
	}
	if o.status == 0 { // only "default"
		o.status, o.answer = 200, s.jsonOf(responses["default"])
	}

	// Azure marks work that goes on, and elsewhere 202 is the only good
	// answer of such an operation: "the request has been accepted for
	// processing, but the processing has not been completed" (RFC 9110).
	o.goesOn, _ = op["x-ms-long-running-operation"].(bool)
	if o.goesOn {
		o.asks = s.progress(o, responses)
	}
	o.goesOn = o.goesOn || (method != "GET" && len(good) == 1 && good[0] == "202")
	return o
}

// progress is what a marked operation of Azure answers with, first by the
// headers that the spec has for it, then by final-state-via. Few specs have
// neither, and then the thing has a provisioningState, or the answer has a
// Location: "If Azure-AsyncOperation isn't one of the header values, then look
// for Location".
// https://learn.microsoft.com/azure/azure-resource-manager/management/async-operations
func (s *Spec) progress(o *operation, responses map[string]any) progress {
	has := map[string]bool{}
	for _, r := range responses {
		headers, _ := s.follow(r)["headers"].(map[string]any)
		for name := range headers {
			has[strings.ToLower(name)] = true
		}
	}
	via := text(asMap(o.raw["x-ms-long-running-operation-options"])["final-state-via"])
	switch {
	case has["azure-asyncoperation"]:
		return byStatus
	case has["location"]:
		return byLocation
	case via == "azure-async-operation":
		return byStatus
	case via == "location" || o.method == "DELETE" || s.states(o.answer) == nil:
		return byLocation
	}
	return byState
}

// states is the schema of the provisioningState in an answer, or nil.
func (s *Spec) states(answer any) *shape {
	if p := s.allProps(s.allProps(answer)["properties"])["provisioningState"]; p != nil {
		return s.shape(p)
	}
	return nil
}

// allows says whether a query parameter can have a value. Azure has one spec
// for each version of an API, and answers to that api-version alone:
// "The api-version query parameter (?api-version=) is invalid."
func (s *Spec) allows(p param, v string) bool {
	if enum := s.shape(p.schema).enum; enum != nil {
		return slices.ContainsFunc(enum, func(e any) bool { return fmt.Sprint(e) == v })
	}
	version := text(asMap(s.doc["info"])["version"])
	return p.name != "api-version" || version == "" || v == version
}

// jsonOf is the schema of the JSON in a response, or nil.
func (s *Spec) jsonOf(response any) any {
	content, _ := s.follow(response)["content"].(map[string]any)
	for _, media := range sortedKeys(content) {
		if takesJSON(media) {
			if m := s.follow(content[media]); m["schema"] != nil {
				return m["schema"]
			}
		}
	}
	return nil
}

func takesJSON(media string) bool {
	media, _, _ = strings.Cut(strings.ToLower(media), ";")
	return media == "*/*" || media == "text/json" || strings.HasPrefix(media, "application/") && strings.HasSuffix(media, "json")
}

// follow is v, or what v refers to.
func (s *Spec) follow(v any) map[string]any {
	m, _ := v.(map[string]any)
	for range 20 {
		ref, ok := m["$ref"].(string)
		if !ok {
			return m
		}
		var at any = s.doc
		for _, key := range strings.Split(strings.TrimPrefix(ref, "#/"), "/") {
			in, _ := at.(map[string]any)
			at = in[strings.NewReplacer("~1", "/", "~0", "~").Replace(key)]
		}
		m, _ = at.(map[string]any)
	}
	return m
}

// find is the route of a request's path, which is still escaped, and the
// values of its parameters. A route with fixed words goes before one with a
// parameter in the same place, as OpenAPI wants it.
func (s *Spec) find(path string) (*route, map[string]string) {
	parts := split(path)
	var best *route
	var values map[string]string
	for _, r := range s.routes {
		if best != nil && !fixedFirst(r.parts, best.parts) {
			continue
		}
		if got := map[string]string{}; s.matches(r, r.parts, parts, got) {
			best, values = r, got
		}
	}
	return best, values
}

// matches says whether the parts of a path are those of a template. A parameter
// that goes into a path as it is can be several of them.
func (s *Spec) matches(r *route, template, parts []string, values map[string]string) bool {
	if len(template) == 0 || len(parts) == 0 {
		return len(template) == len(parts)
	}
	t, part := template[0], parts[0]
	name, ok := whole(t)
	switch {
	case ok && r.raw[name]:
		for n := len(parts); n > 0; n-- {
			if s.matches(r, template[1:], parts[n:], values) {
				values[name] = unescape(strings.Join(parts[:n], "/"))
				return true
			}
		}
		return false
	case ok:
		values[name] = unescape(part)
	case strings.Contains(t, "{"):
		// Part of a word, as in {id}.json or {a}...{b}: only the
		// fixed text around the parameters is looked at.
		before, after := t[:strings.Index(t, "{")], t[strings.LastIndex(t, "}")+1:]
		if !strings.HasPrefix(part, before) || !strings.HasSuffix(part, after) {
			return false
		}
		if name, ok := whole(strings.TrimSuffix(t, after)); ok { // {secretsId}:addVersion
			values[name] = unescape(strings.TrimSuffix(part, after))
		}
	case t != part && !(s.fold && strings.EqualFold(t, part)):
		return false
	}
	return s.matches(r, template[1:], parts[1:], values)
}

func fixedFirst(a, b []string) bool {
	free := func(part string) int { // {id}:enable goes before {id}
		if _, all := whole(part); all {
			return 2
		} else if strings.Contains(part, "{") {
			return 1
		}
		return 0
	}
	for i := range min(len(a), len(b)) {
		if x, y := free(a[i]), free(b[i]); x != y {
			return x < y
		}
	}
	return len(a) > len(b)
}

func (s *Spec) route(template string) *route {
	for _, r := range s.routes {
		if r.template == template || s.fold && strings.EqualFold(r.template, template) {
			return r
		}
	}
	return nil
}

// guarded says whether an operation of a route knows the If-Match header.
func (r *route) guarded() bool {
	for _, o := range r.ops {
		if slices.ContainsFunc(o.params, func(p param) bool { return p.in == "header" && strings.EqualFold(p.name, "If-Match") }) {
			return true
		}
	}
	return false
}

// whole is the name in a part of a path that is one parameter.
func whole(part string) (string, bool) {
	if strings.HasPrefix(part, "{") && strings.Count(part, "{") == 1 && strings.HasSuffix(part, "}") {
		return part[1 : len(part)-1], true
	}
	return "", false
}

func (r *route) names() []string {
	var out []string
	for _, p := range r.parts {
		if name, ok := whole(p); ok {
			out = append(out, name)
		}
	}
	return out
}

func split(path string) []string { return strings.Split(strings.Trim(path, "/"), "/") }

func text(v any) string { t, _ := v.(string); return t }

func list(v any) []any { l, _ := v.([]any); return l }

func sortedKeys[T any](m map[string]T) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Letters is a name without anything that is only a way to write it: hook_id,
// hookId and hook-id are the same.
func Letters(name string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, name)
}

// words are the parts of a name: hookId and hook_id are [hook id].
func words(name string) []string {
	var out []string
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			out = append(out, strings.ToLower(string(cur)))
			cur = nil
		}
	}
	runes := []rune(name)
	for i, r := range runes {
		switch {
		case !unicode.IsLetter(r) && !unicode.IsDigit(r):
			flush()
			continue
		case unicode.IsUpper(r) && i > 0 && (unicode.IsLower(runes[i-1]) || i+1 < len(runes) && unicode.IsLower(runes[i+1])):
			flush()
		}
		cur = append(cur, r)
	}
	flush()
	return out
}
