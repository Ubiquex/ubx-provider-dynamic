package standin

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// This file is the stand-in for the APIs of Google. It reads their Discovery
// documents by itself, and nothing here is from the translation that the provider
// makes of them. What the documents don't say is from Google's own guide, the
// API Improvement Proposals: https://google.aip.dev.

// resource is a thing of Google: the methods that a document has together for it.
type resource struct {
	item   *route // where it is read
	get    *operation
	create *operation
	delete *operation
	// stays is that it can be read after the delete, and says that it is destroyed.
	stays bool
	// off is that the API shows it all the time, and says whether it is enabled.
	off    bool
	change []*operation

	giver  Giver
	query  string // the parameter of the query that has the ID, for ByAddress
	inBody string // the property that has it, for ByBody, with a dot in it for one inside another
	// whole is that the name in the thing is its whole path, and pathInBody that
	// the client writes that.
	whole, pathInBody bool
	// in is the property of the body that has the thing, if there is more in the
	// body than that.
	in string
	// takes is what a client can say: the thing, and what is beside it.
	takes any
	// thing is the schema of the thing. An answer has it at wrap, and the one to a
	// create at made, or nowhere if made is nil and it is another schema.
	thing      any
	wrap, made []string
}

// ReadDiscovery reads the raw_spec of a member for an API of Google, a Discovery
// Document. It has the same schemas as OpenAPI in other places:
// https://developers.google.com/discovery/v1/reference/apis
func ReadDiscovery(raw []byte) (*Spec, error) {
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("read spec: %w", err)
	}
	doc = asMap(filled(doc))
	all := asMap(pointed(doc["schemas"]))
	annotateServer(all)
	for _, v := range all {
		annotate(v)
	}
	s := &Spec{bare: true, marked: true, shapes: map[string]*shape{}, resources: map[*route]*resource{}, of: map[*operation]*resource{},
		doc: map[string]any{"components": map[string]any{"schemas": all}}}
	var walk func(node any, above map[string]*operation)
	walk = func(node any, above map[string]*operation) {
		for _, name := range sortedKeys(asMap(node)) {
			r := asMap(asMap(node)[name])
			ops := map[string]*operation{}
			for _, called := range sortedKeys(asMap(r["methods"])) {
				ops[called] = s.method(asMap(asMap(r["methods"])[called]))
			}
			// "Creates a new SecretVersion containing secret data and attaches it to an
			// existing Secret", says the addVersion of a secret.
			if add := above["addVersion"]; add != nil && name == "versions" {
				ops["create"] = add
			}
			// "Enable a service so that it can be used with a project", and "Links a Google
			// Cloud Storage bucket to a Firebase project".
			for on, off := range map[string]string{"enable": "disable", "addFirebase": "removeFirebase"} {
				if ops[on] != nil && ops[off] != nil && ops["create"] == nil && ops["destroy"] == nil && ops["get"] != nil && ops[on].route.template == ops["get"].route.template+":"+on {
					ops["create"], ops["delete"] = ops[on], ops[off]
				}
			}
			s.together(text(doc["name"]), name, ops)
			s.guards(ops)
			walk(r["resources"], ops)
		}
	}
	walk(doc["resources"], nil)
	return s, nil
}

// method is one method of a document as an operation of its path.
func (s *Spec) method(m map[string]any) *operation {
	path := text(m["flatPath"])
	if path == "" {
		path = text(m["path"])
	}
	if rest, ok := strings.CutPrefix(path, "v1/{v1Id}/{v1Id1}/services/"); ok {
		// "The EnableService and DisableService methods currently only support projects."
		path = "v1/projects/{projectsId}/services/" + rest
	}
	at := s.route(path)
	if at == nil {
		at = &route{template: path, parts: split(path), ops: map[string]*operation{}, raw: map[string]bool{}}
		s.routes = append(s.routes, at)
	}
	o := &operation{method: text(m["httpMethod"]), route: at, raw: m, bodies: map[string]any{}, answer: pointed(m["response"]), status: 200}
	for _, name := range sortedKeys(asMap(m["parameters"])) {
		p := asMap(asMap(m["parameters"])[name])
		one := param{name: name, in: text(p["location"]), schema: p}
		one.required, _ = p["required"].(bool)
		o.params = append(o.params, one)
	}
	if m["request"] != nil {
		o.bodies["application/json"] = pointed(m["request"])
	}
	at.ops[o.method] = o
	return o
}

// together finds what the methods of one node do to the thing there.
func (s *Spec) together(api, collection string, ops map[string]*operation) {
	r := &resource{}
	for _, called := range sortedKeys(ops) {
		o, verb := ops[called], strings.ToLower(words(called)[0])
		switch {
		case o.method == "GET" && (called == "get" || verb == "get" && strings.HasPrefix(called, "Get")):
			r.get, r.item = o, o.route
		case (verb == "create" || verb == "insert") && o.method != "GET" && (called == verb || r.create == nil):
			r.create = o
		case verb == "delete" && (called == "delete" || strings.HasPrefix(called, "Delete")) || o.method == "DELETE" && r.delete == nil && verb == "drop":
			r.delete = o
		case called == "destroy" && ops["delete"] == nil:
			// "Sets the state of the SecretVersion to DESTROYED and irrevocably destroys the
			// secret data."
			r.delete, r.stays = o, true
		case called == "patch" || called == "update" || strings.HasPrefix(called, "Update") || strings.HasPrefix(called, "partialUpdate"):
			r.change = append(r.change, o)
		}
	}
	if r.get == nil || r.create == nil || len(r.item.names()) == 0 {
		return
	}
	if _, ends := whole(r.item.parts[len(r.item.parts)-1]); !ends || s.resources[r.item] != nil {
		return
	}
	r.off = ops["enable"] != nil && ops["enable"] == r.create
	s.resources[r.item] = r
	for _, o := range append([]*operation{r.get, r.create, r.delete}, r.change...) {
		if o != nil {
			s.of[o] = r
		}
	}
	s.places(r)
	s.name(api, collection, r)
}

// places finds where the answers have the thing.
func (s *Spec) places(r *resource) {
	r.thing = r.get.answer
	// The portals of Apigee answer with "data", beside a status and an errorCode.
	if props := s.allProps(r.thing); props["errorCode"] != nil && props["data"] != nil {
		r.thing, r.wrap = props["data"], []string{"data"}
	}
	r.made = r.wrap
	if answer := r.create.answer; ref(answer) != ref(r.get.answer) && !s.works(r.create) {
		r.made = nil
		for name, p := range s.allProps(answer) { // HmacKey has its metadata, and the secret
			if refersTo(p, ref(r.thing)) {
				r.made = []string{name}
			}
			for inner, q := range s.allProps(p) { // "clientCert: The new client certificate and private key."
				if refersTo(q, ref(r.thing)) && name == "clientCert" {
					r.made = []string{name, inner}
					return
				}
			}
		}
	}
}

// works says whether an operation is answered with one that goes on.
func (s *Spec) works(o *operation) bool {
	props := s.allProps(o.answer)
	return strings.HasSuffix(ref(o.answer), "Operation") && (props["done"] != nil || props["status"] != nil)
}

// The fixed words at the beginning of a description, as the guide has them:
// "The documentation must include an unadorned leading annotation"
// (https://google.aip.dev/203). Compute has an older way to write them.
var (
	saysOutput    = regexp.MustCompile(`^(\[?(?i:optional|required|immutable|identifier)[\].:]+ )*\[?(?i:output only)[\].:]`)
	saysRequired  = regexp.MustCompile(`^(\[?(?i:immutable|identifier|input only)[\].:]+ )*\[?(?i:required)[\].:]`)
	saysImmutable = regexp.MustCompile(`^(\[?(?i:optional|required|identifier|input only)[\].:]+ )*\[?(?i:immutable)[\].:]`)
	saysInput     = regexp.MustCompile(`^(\[?(?i:optional|required|immutable|identifier)[\].:]+ )*\[?(?i:input only)[\].:]`)
)

// required is that a property can't be missing when something is made. Compute
// says that in an annotation with the methods that want it.
func required(p map[string]any) bool {
	for _, id := range list(asMap(p["annotations"])["required"]) {
		if words := strings.Split(text(id), "."); strings.HasPrefix(words[len(words)-1], "insert") || strings.HasPrefix(words[len(words)-1], "create") {
			return true
		}
	}
	return saysRequired.MatchString(strings.TrimSpace(text(p["description"])))
}

// annotate writes what the descriptions in a schema say in the words that
// OpenAPI has for it.
func annotate(v any) {
	m := asMap(v)
	if m == nil {
		return
	}
	said := strings.TrimSpace(text(m["description"]))
	if saysOutput.MatchString(said) || saysServer.MatchString(said) {
		m["readOnly"] = true
	}
	switch fixed, hidden := saysImmutable.MatchString(said), saysInput.MatchString(said); {
	case m["readOnly"] == true:
	case fixed && hidden:
		m["x-ms-mutability"] = []any{"create"}
	case fixed:
		m["x-ms-mutability"] = []any{"create", "read"}
	case hidden:
		m["x-ms-mutability"] = []any{"create", "update"}
	}
	// "The default must be the first value, and end in _UNSPECIFIED", and it
	// stands for no value (https://google.aip.dev/126).
	if enum := list(m["enum"]); len(enum) > 1 {
		m["enum"] = slices.DeleteFunc(slices.Clone(enum), func(e any) bool { return strings.HasSuffix(text(e), "UNSPECIFIED") })
	}
	if m["type"] == "any" {
		delete(m, "type")
	}
	if f := text(m["format"]); m["type"] == "string" && (f == "int64" || f == "uint64") {
		m["format"] = "google-" + f
	}
	var needs []any
	props := asMap(m["properties"])
	for _, name := range sortedKeys(props) {
		if annotate(props[name]); required(asMap(props[name])) && asMap(props[name])["readOnly"] != true {
			needs = append(needs, name)
		}
	}
	if needs != nil {
		m["required"] = needs
	}
	if m["type"] == "object" && len(props) > 0 {
		m["additionalProperties"] = false // "Invalid JSON payload received. Unknown name"
	}
	annotate(m["items"])
	if extra := asMap(m["additionalProperties"]); extra != nil {
		annotate(extra)
	}
	if ref := text(m["$ref"]); ref != "" && (m["readOnly"] == true || m["x-ms-mutability"] != nil) {
		// Beside a reference it is about this one property.
		m["allOf"] = []any{map[string]any{"$ref": ref}}
		delete(m, "$ref")
	}
}

// name finds out who gives a new thing its ID.
//
//  1. "The request message must contain a {resource}_id field for the resource ID"
//     (https://google.aip.dev/133), which comes in the query, or in the body if
//     that is a message of its own.
//  2. An older API has the name in the body. It is the ID by itself, or, if the
//     path of the read has a whole name in it, the whole name.
//  3. If the description of the name says that the server makes it, or says
//     nothing of how a client writes one, the server does.
func (s *Spec) name(api, collection string, r *resource) {
	thing, takes := r.thing, s.wholeBody(r.create)
	props := s.allProps(thing)
	r.whole = strings.Contains(text(r.get.raw["path"]), "{+") && s.shape(props["name"]).kind == "string"
	if said := text(s.follow(props["name"])["description"]); api == "apigee" && !strings.Contains(said, "/") {
		r.whole = false // "Name of the API proxy.", which is hello-world and no path
	}
	r.takes = takes
	defer func() {
		// A sink has "the client-assigned sink identifier", and no path.
		if r.giver == ByBody && r.inBody == "name" && !r.pathInBody {
			r.whole = false
		}
	}()
	if is, ok := documented[api+"."+collection]; ok {
		defer func() { r.giver, r.inBody, r.pathInBody = is.who, is.at, false }()
	}
	parents := r.item.names()
	x := parents[len(parents)-1]
	parents = parents[:len(parents)-1]

	if takes != nil && ref(takes) != ref(thing) {
		beside := map[string]any{}
		for _, name := range sortedKeys(s.allProps(takes)) {
			if refersTo(s.allProps(takes)[name], ref(thing)) {
				r.in = name
			} else {
				beside[name] = s.allProps(takes)[name]
			}
		}
		if id := s.idAmong(beside, collection, x, parents, s.shape(props["name"])); id != "" {
			r.giver, r.inBody = ByBody, id
		}
		if r.in != "" {
			for name := range beside {
				if name == r.inBody || onTheWay[name] || strings.HasPrefix(text(asMap(beside[name])["description"]), "Deprecated") || slices.ContainsFunc(parents, func(p string) bool { return alike(p, name) }) {
					delete(beside, name)
				}
			}
			r.takes = map[string]any{"allOf": []any{thing, map[string]any{"type": "object", "properties": beside, "required": besideNeeds(beside)}}}
		}
	}
	switch {
	case r.create.route == r.item || strings.HasPrefix(r.create.route.template, r.item.template+":"):
		r.giver = ByAddress
		return
	case r.giver != "":
		return
	}
	query := map[string]any{}
	for _, p := range r.create.params {
		if p.in == "query" {
			query[p.name] = p.schema
		}
	}
	if id := s.idAmong(query, collection, x, parents, nil); id != "" {
		r.giver, r.query = ByAddress, id
		return
	}

	body := s.allProps(r.takes)
	called := s.shape(body["name"])
	said := text(s.follow(body["name"])["description"])
	r.giver = ByAPI
	switch {
	case !r.whole && !strings.HasSuffix(x, "Id") && !slices.Contains(parents, "name") && s.canSay(r.takes, "name") && !generated.MatchString(said):
		r.giver, r.inBody = ByBody, "name" // the address of compute has an address too
	case !r.whole:
		// {instance} is the name of the instance, and {datasetId} the
		// datasetReference.datasetId of the dataset.
		for _, name := range sortedKeys(body) {
			sh := s.shape(body[name])
			if sh.kind == "string" && !sh.readOnly && (names(name, x) || name == "id" && called.readOnly) && !generated.MatchString(text(s.follow(body[name])["description"])) {
				r.giver, r.inBody = ByBody, name
				return
			}
			if inner := s.allProps(body[name]); strings.HasSuffix(name, "Reference") {
				for id := range inner {
					if names(id, x) && strings.HasPrefix(id, strings.TrimSuffix(name, "Reference")) {
						r.giver, r.inBody = ByBody, name+"."+id
						return
					}
				}
			}
		}
		if called.kind == "string" && !called.readOnly && !generated.MatchString(said) && !(api != "apigee" && strings.HasSuffix(x, "Id") && body["id"] != nil) {
			r.giver, r.inBody = ByBody, "name"
		}
	case body["name"] != nil && !called.readOnly && !generated.MatchString(said) && (s.shape(r.takes).required["name"] || written.MatchString(said) || r.in != ""):
		r.giver, r.inBody = ByBody, "name"
		r.pathInBody = !strings.Contains(said, "lient-assigned") && (strings.Contains(said, "/") || strings.Contains(said, "esource name"))
	default:
		for _, name := range sortedKeys(body) {
			// The projectId is beside the name of a project, which has its number.
			if sh := s.shape(body[name]); sh.kind == "string" && !sh.readOnly && (name == "id" && called.readOnly || Letters(name) == Letters(singular(collection))+"id") && !generated.MatchString(text(s.follow(body[name])["description"])) {
				r.giver, r.inBody = ByBody, name
			}
		}
	}
}

// names is that a property has the ID that a parameter of the path wants. The
// flat path calls a dataset {datasetsId}, and the property is the datasetId.
func names(name, param string) bool {
	short := func(s string) string { return singular(strings.TrimSuffix(Letters(s), "id")) }
	last := words(param)
	return name != "id" && short(name) == short(param) || Letters(name) == Letters(param)+"name" || Letters(name) == Letters(last[len(last)-1])+"name"
}

// documented are the things whose description in the document leaves it open, or
// is wrong, with what the guide of the API says.
var documented = map[string]struct {
	who Giver
	at  string
}{
	// "The relative resource name of the debug token", and nothing says that the
	// server makes the last part, and no create takes it:
	// https://firebase.google.com/docs/reference/appcheck/rest/v1/projects.apps.debugTokens
	"firebaseappcheck.debugTokens": {ByAPI, ""},
	"aiplatform.specialistPools":   {ByAPI, ""},
	// "device is the unique id assigned to the Device", which isn't its deviceId.
	"cloudidentity.devices": {ByAPI, ""},
	// "The numeric ID or the address", and the address is made of the accountId.
	"iam.serviceAccounts":          {ByAPI, ""},
	"siteVerification.webResource": {ByAPI, ""},
	"sqladmin.backupRuns":          {ByAPI, ""},
	// "it's a [Output Only] numeric ID allocated by GCE", for what is in an
	// organization.
	"compute.firewallPolicies":             {ByAPI, "name"},
	"compute.organizationSecurityPolicies": {ByAPI, "id"},
	// "organizations/{org}/developers/{developer_email}", and a key is found by its
	// consumerKey.
	"apigee.attachments":   {ByAPI, "name"},
	"apigee.apicategories": {ByAPI, "id"}, // "a UUID"
	"apigee.developers":    {ByBody, "email"},
	"apigee.keys":          {ByBody, "consumerKey"},
}

var (
	generated = regexp.MustCompile(`(?i)(assigned|generated|created|chosen|determined|managed|set) (internally |automatically )?by (the )?(server|service|system|cloud|api|google)|(server|system|service|auto)[- ]?(assigned|generated)|automatically (assigned|generated)|is generated|generated (numeric )?id|is ignored when|field is ignored|must not be set|should not be specified|assigns a unique name|random id`)
	written   = regexp.MustCompile(`(?i)can be specified|may contain|must (begin|start|be (one of|of the form|unique|in the format))|after you create|provided by the client|specified for the|values are of the form|user-specified|(caller|client)[- ](specified|assigned)|PIPELINE_ID`)
)

// onTheWay are properties of a request that say something about the request.
var onTheWay = map[string]bool{"parent": true, "validateOnly": true, "requestId": true, "responseView": true, "requestMetadata": true, "createMask": true}

func besideNeeds(props map[string]any) []any {
	var out []any
	for _, name := range sortedKeys(props) {
		if required(asMap(props[name])) {
			out = append(out, name)
		}
	}
	return out
}

func refersTo(v any, to string) bool {
	m := asMap(v)
	return text(m["$ref"]) == to || slices.ContainsFunc(list(m["allOf"]), func(p any) bool { return ref(p) == to })
}

// alike is that a property says what a parameter of the path says already:
// projectId, project and {projectsId} are the same.
func alike(param, name string) bool {
	short := func(s string) string {
		return strings.TrimSuffix(strings.TrimSuffix(Letters(s), "id"), "s")
	}
	return short(param) == short(name)
}

// idAmong is the one of some names that has the ID of a new thing in a
// collection.
func (s *Spec) idAmong(among map[string]any, collection, x string, parents []string, name *shape) string {
	one := singular(collection)
	var maybe []string
	for _, n := range sortedKeys(among) {
		if sh := s.shape(among[n]); sh.kind != "string" || onTheWay[n] || slices.ContainsFunc(parents, func(p string) bool { return alike(p, n) }) {
			continue
		}
		switch l := Letters(n); {
		case l == Letters(one)+"id" || l == Letters(x) && l != "name":
			return n
		case n == "clientOperationId" || n == "externalId" || n == "parentId" || n == "replaceJobId" || n == "locationId" || n == "projectId" || n == "accountId":
		case strings.HasSuffix(n, "Id"), n == "name" && name != nil && name.kind == "string" && name.readOnly:
			maybe = append(maybe, n)
		case l == Letters(one)+"name":
			return n
		}
	}
	// identityAwareProxyClients has a clientId, and deidentifyTemplates a
	// templateId.
	for _, n := range maybe {
		if w := words(one); Letters(n) == w[len(w)-1]+"id" {
			return n
		}
	}
	if len(maybe) == 1 {
		return maybe[0]
	}
	return ""
}

func singular(collection string) string {
	switch {
	case strings.HasSuffix(collection, "ies"):
		return strings.TrimSuffix(collection, "ies") + "y"
	case strings.HasSuffix(collection, "sses"), strings.HasSuffix(collection, "xes"), strings.HasSuffix(collection, "ches"):
		return strings.TrimSuffix(collection, "es")
	}
	return strings.TrimSuffix(collection, "s")
}

// resourceAt is the thing that is read at a path, whatever its parameters are
// called there.
func (s *Spec) resourceAt(template string) *resource {
	want := blank(template)
	for item, r := range s.resources {
		if blank(item.template) == want {
			return r
		}
	}
	return nil
}

var inBraces = regexp.MustCompile(`\{[^{}]*\}`)

func blank(path string) string {
	return inBraces.ReplaceAllString(strings.Trim(path, "/"), "{}")
}

// googleInput is input for a thing of Google. The values for the path have the
// names that read has for them.
func (s *Standin) googleInput(read string, e extent) (Input, error) {
	r := s.spec.resourceAt(read)
	if s.spec.guardOf(read) != nil {
		in := Input{Path: map[string]string{}, Made: true}
		for _, name := range inBraces.FindAllString(read, -1) {
			in.Path[strings.Trim(name, "{}")] = "example"
		}
		return in, nil
	}
	if r == nil {
		return Input{}, fmt.Errorf("the document has nothing that is created and read at %s", read)
	}
	names := inBraces.FindAllString(read, -1)
	for i := range names {
		names[i] = strings.Trim(names[i], "{}")
	}
	in := Input{Path: map[string]string{}, Param: names[len(names)-1], Giver: r.giver, Made: true, Again: r.create.has("requestId")}
	for _, name := range names {
		in.Path[name] = "example"
	}
	for _, p := range r.create.params {
		if p.in == "query" && p.name != r.query && (p.required || p.name == "parent" || p.name == "parentId" && !s.spec.canSay(r.takes, "parent")) {
			in.Path[p.name] = "example"
		}
	}
	in.Body, _ = s.spec.make(s.spec.shape(r.takes), e, 0).(map[string]any)
	if in.Body == nil || len(s.spec.allProps(r.takes)) == 0 {
		in.Body = map[string]any{} // {"type": "object"} is an empty message in a document of Google, and not an open one
	}
	if r.whole && r.giver != ByBody || r.pathInBody {
		delete(in.Body, "name") // it is said in the path already
	}
	switch {
	case r.giver == ByAPI:
		delete(in.Path, in.Param)
		in.At = slices.Concat(r.made, s.spec.idIn(r))
	case r.giver == ByBody && (r.in == "" || r.inBody == "name") && !r.pathInBody && s.spec.hasOwn(r.takes, strings.Split(r.inBody, ".")[0]) && s.spec.hasOwn(r.thing, strings.Split(r.inBody, ".")[0]):
		in.At = strings.Split(r.inBody, ".")
		put(in.Body, in.At, "example")
		delete(in.Path, in.Param) // it is written once
		for name := range s.spec.parentsIn(r, in.At) {
			delete(asMap(in.Body[in.At[0]]), name)
		}
	case r.giver == ByBody:
		delete(in.Body, r.inBody)
	}
	return in, nil
}

// parentsIn are the parents that a reference has beside the ID.
func (s *Spec) parentsIn(r *resource, at []string) map[string]bool {
	out := map[string]bool{}
	if len(at) < 2 {
		return out
	}
	names := r.item.names()
	for name := range s.allProps(s.allProps(r.takes)[at[0]]) {
		if name != at[1] && slices.ContainsFunc(names[:len(names)-1], func(p string) bool { return Letters(p) == Letters(name) }) {
			out[name] = true
		}
	}
	return out
}

func (o *operation) has(query string) bool {
	return slices.ContainsFunc(o.params, func(p param) bool { return p.in == "query" && p.name == query })
}

func (s *Spec) canSay(schema any, name string) bool {
	return s.hasOwn(schema, name) && !s.shape(s.allProps(schema)[name]).readOnly
}

func (s *Spec) hasOwn(schema any, name string) bool { return s.allProps(schema)[name] != nil }

// idIn is where an answer has the ID that the API gave.
func (s *Spec) idIn(r *resource) []string {
	props, names := s.allProps(r.thing), r.item.names()
	if r.whole {
		return []string{"name"}
	}
	if r.giver == ByAPI && r.inBody != "" {
		return []string{r.inBody}
	}
	for _, want := range append(meanings(names[len(names)-1]), "id", "name") {
		for _, name := range sortedKeys(props) {
			if k := s.shape(props[name]).kind; Letters(name) == want && (k == "string" || k == "integer") {
				return []string{name}
			}
		}
	}
	return nil
}

// oneOfGoogle is a thing that was made.
type oneOfGoogle struct {
	*thing
	of     *resource
	values map[string]string
	work   *working
	// was is the thing before the change that goes on.
	was *thing
	// destroyed is that only its number is left.
	destroyed bool
}

// working is an operation of Google. It is asked for twice until it has ended.
type working struct {
	name   string
	poll   *route
	schema any
	verb   string
	on     *oneOfGoogle
	left   int
	begun  bool
}

// serveGoogle is serve for an API of Google.
func (s *Standin) serveGoogle(header http.Header, req *http.Request, raw []byte, e *Exchange) any {
	refuse := func(status int, reason Reason, format string, args ...any) any {
		e.Status, e.Reason, e.Text = status, reason, fmt.Sprintf(format, args...)
		return map[string]any{"error": map[string]any{"code": status, "message": e.Text, "status": http.StatusText(status)}}
	}
	for _, w := range s.ops {
		if at := s.pollAt(w); req.Method == "GET" && at != "" && at == req.URL.Path {
			header.Set("X-Ms-Retry-After-Ms", "1") // not Google's, so that a test doesn't wait
			return s.goesGoogle(w, e)
		}
	}
	if g, o := s.spec.guardAt(req.Method, req.URL.Path); g != nil {
		return s.servePolicy(req, raw, e, g, o)
	}
	r, values := s.spec.find(req.URL.EscapedPath())
	if r == nil {
		return refuse(404, Path, "the API has no such path")
	}
	o := r.ops[req.Method]
	if o == nil {
		return refuse(405, Path, "%s has no %s", r.template, req.Method)
	}
	query := req.URL.Query()
	for _, name := range sortedKeys(query) {
		if !o.has(name) {
			return refuse(400, Query, "Unknown name %q: Cannot bind query parameter", name)
		}
	}
	for _, p := range o.params {
		if p.in == "query" && p.required && query.Get(p.name) == "" && !s.Forgive[Query] {
			return refuse(400, Query, "Required parameter: %s", p.name)
		}
	}
	id := query.Get("requestId")
	if id != "" && !isUUID.MatchString(id) {
		return refuse(400, Query, "requestId is %s, and it must be a UUID", id)
	}
	if had := s.asked[id]; id != "" && had != nil {
		if req.Method+" "+req.URL.Path != had.what {
			return refuse(400, Query, "the requestId %s was the one of another request", id)
		}
		e.Status = 200
		return had.answer
	}

	if g := s.spec.guarded[o]; g != nil {
		return s.servePolicy(req, raw, e, g, o)
	}
	of := s.spec.of[o]
	if of == nil {
		return refuse(501, Other, "this stand-in has no %s %s, which is no way to make, read, change or delete a thing", req.Method, r.template)
	}
	var body map[string]any
	if schema := s.spec.wholeBody(o); schema != nil {
		if len(raw) == 0 {
			raw = []byte("{}")
		}
		if e.Body != "" && !strings.HasPrefix(e.Type, "application/json") {
			return refuse(400, Media, "a body of type %s isn't taken", e.Type)
		}
		dec := json.NewDecoder(strings.NewReader(string(raw)))
		dec.UseNumber()
		var sent any
		if err := dec.Decode(&sent); err != nil {
			return refuse(400, Value, "Invalid JSON payload received: %v", err)
		}
		// "Any fields in the request message which are bound by the path template"
		// have their value from there (google/api/http.proto).
		if m := asMap(sent); m != nil {
			for name := range s.spec.allProps(schema) {
				before, after, bound := strings.Cut(text(o.raw["path"]), "{+"+name+"}")
				if bound && m[name] == nil && s.spec.canSay(schema, name) {
					m[name] = strings.TrimSuffix(strings.TrimPrefix(strings.Trim(req.URL.Path, "/"), before), after)
				}
			}
		}
		s.merging = slices.Contains(of.change, o) && o.method == "PATCH" && s.spec.maskOf(o).name == "" // see saysNulls for what becomes of one
		kept, wrong := s.weigh(s.spec.shape(schema), sent, "", 0)
		s.merging = false
		if of.giver == ByAPI { // nobody can send what the API will make up
			wrong = slices.DeleteFunc(wrong, func(c complaint) bool { return c.text == "name is required" })
		}
		wrong = slices.DeleteFunc(wrong, func(c complaint) bool { return s.Forgive[c.reason] })
		if slices.Contains(of.change, o) {
			wrong = s.partly(o, of, query, asMap(sent), wrong)
		}
		if len(wrong) > 0 {
			var all []string
			for _, c := range wrong {
				all = append(all, c.text)
			}
			return refuse(400, wrong[0].reason, "%s", strings.Join(all, "; "))
		}
		body = asMap(kept)
	} else if len(raw) > 0 {
		return refuse(400, Unknown, "there is a body, and %s %s takes none", req.Method, r.template)
	}

	// The parameters of the thing, wherever the request has them.
	at := map[string]string{}
	for _, name := range of.item.names() {
		if at[name] = values[name]; at[name] != "" {
			continue
		}
		for q := range query {
			if Letters(q) == Letters(name) {
				at[name] = query.Get(q)
			}
		}
		// A record of a DNS zone is read by its name and its type.
		if v, ok := body[name].(string); ok && o == of.create && at[name] == "" {
			at[name] = v
		}
	}
	names := of.item.names()
	x := names[len(names)-1]

	if o == of.create {
		var wrong string
		if at[x], wrong = s.googleID(of, at, query, body); wrong != "" {
			return refuse(400, Missing, "%s", wrong)
		}
		key := s.googleKey(of, at)
		if had := s.google[key]; had != nil {
			return refuse(409, Other, "Resource '%s' already exists", key)
		}
		if of.in != "" { // what the client has said, in one
			flat := maps.Clone(asMap(body[of.in]))
			for name, v := range body {
				if name != of.in && name != of.inBody {
					if flat == nil {
						flat = map[string]any{}
					}
					flat[name] = v
				}
			}
			body = flat
		}
		t := &oneOfGoogle{thing: &thing{body: body, id: at[x], create: of.takes, home: of.item}, of: of, values: at}
		s.google[key], s.things[key] = t, t.thing
		s.made = append(s.made, fmt.Sprintf("%s %s made a thing that is read at %s.", o.method, r.template, key))
		s.makes++
		return s.remember(id, req, s.answerGoogle(header, o, t, "create", e))
	}

	t := s.google[s.googleKey(of, at)]
	if t == nil && of.off && o == of.get {
		show := s.shownGoogle(&oneOfGoogle{thing: &thing{id: at[x]}, of: of, values: at})
		show["state"] = "DISABLED"
		e.Status = 200
		return show
	}
	if t == nil {
		return refuse(404, s.whyNone(), "Resource '%s' was not found. %s", s.googleKey(of, at), strings.Join(s.made, " "))
	}
	if t.work != nil && t.work.verb == "create" {
		return refuse(404, Waiting, "the create goes on, and there is nothing to see yet")
	}
	if sent := query.Get("etag"); (o == of.get || o == of.delete) && sent != "" && sent != t.etag() {
		return refuse(409, Header, "The etag is %s, and the request has %s", t.etag(), sent)
	}
	switch o {
	case of.get:
		show := *t
		if t.was != nil {
			show.thing = t.was
		}
		out := around(t.of.wrap, s.shownGoogle(&show))
		if t.work != nil {
			e.Reason, e.Text = Waiting, "the "+t.work.verb+" goes on, and what is there isn't the end of it"
		}
		s.seen, s.place, e.Status = out, t.of.wrap, 200
		return out
	case of.delete:
		if t.work != nil {
			return refuse(409, Waiting, "another operation on it is in progress")
		}
		if t.destroyed {
			return refuse(400, Other, "it is destroyed already")
		}
		return s.remember(id, req, s.answerGoogle(header, o, t, "delete", e))
	}
	if t.work != nil {
		return refuse(409, Waiting, "another operation on it is in progress")
	}
	was := *t.thing
	if status, reason, text := s.changeGoogle(o, t, query, req.Header.Get("If-Match"), body); reason != "" {
		return refuse(status, reason, "%s", text)
	}
	t.writes++
	answer := s.answerGoogle(header, o, t, "change", e)
	if t.work != nil {
		t.was = &was
	}
	return s.remember(id, req, answer)
}

var isUUID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[1-5][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

// before is a request with an ID, and its answer.
type before struct {
	what   string
	answer any
}

func (s *Standin) remember(id string, req *http.Request, answer any) any {
	if id != "" {
		s.asked[id] = &before{req.Method + " " + req.URL.Path, answer}
	}
	return answer
}

func (s *Standin) whyNone() Reason {
	if len(s.made) > 0 && len(s.google) > 0 {
		return ID
	}
	return Gone
}

// googleID is the ID of a new thing, or what is wrong with the request.
func (s *Standin) googleID(of *resource, at map[string]string, query url.Values, body map[string]any) (id, wrong string) {
	names := of.item.names()
	x := names[len(names)-1]
	switch of.giver {
	case ByAddress:
		if of.query == "" {
			return at[x], ""
		}
		if id = query.Get(of.query); id == "" {
			return "", "the query parameter " + of.query + " has the ID, and it isn't there"
		}
		return id, ""
	case ByBody:
		in := body
		if of.in != "" && of.inBody == "name" {
			in = asMap(body[of.in])
		}
		path := strings.Split(of.inBody, ".")
		if id, _ = valueAt(in, path).(string); id == "" {
			return "", of.inBody + " has the ID, and it isn't there"
		}
		for name := range s.spec.parentsIn(of, path) {
			for param, v := range at {
				if Letters(param) == Letters(name) && asMap(body[path[0]])[name] != v {
					return "", fmt.Sprintf("%s.%s must be %s", path[0], name, v)
				}
			}
		}
		if !of.pathInBody {
			return id, ""
		}
		values := maps.Clone(at)
		values[x] = ""
		before := s.wholeName(of, values)
		if !strings.HasPrefix(id, before) || id == before {
			return "", fmt.Sprintf("name is %s, and it must be %s and the ID", id, before)
		}
		return id[len(before):], ""
	}
	if of.item.names()[len(names)-1] == "" {
		return "", ""
	}
	if s.Forgive[ID] && s.Adopt != "" {
		return s.Adopt, ""
	}
	return newNumber, ""
}

// wholeName is the name of a thing: its path without the version.
func (s *Standin) wholeName(of *resource, values map[string]string) string {
	var out []string
	for i, p := range of.item.parts {
		if name, ok := whole(p); ok {
			p = values[name]
		} else if i == 0 {
			continue // the version
		}
		out = append(out, p)
	}
	return strings.Join(out, "/")
}

func (s *Standin) googleKey(of *resource, values map[string]string) string {
	var out strings.Builder
	for _, p := range of.item.parts {
		if name, ok := whole(p); ok {
			p = url.PathEscape(values[name])
		}
		out.WriteString("/" + p)
	}
	return out.String()
}

// shownGoogle is what a read shows of a thing.
func (s *Standin) shownGoogle(t *oneOfGoogle) map[string]any {
	schema := t.of.thing
	out := asMap(s.spec.full(schema))
	if out == nil {
		out = map[string]any{}
	}
	s.agree(out, schema, t.of.takes)
	s.unmake(out, t.body, t.of.takes)
	s.lay(out, t.body, schema)
	s.leaveOut(out, t.out, schema)
	props := s.spec.allProps(schema)
	if t.of.whole {
		out["name"] = s.wholeName(t.of, t.values)
	} else if path := strings.Split(t.of.inBody, "."); t.of.giver == ByBody && valueAt(out, path) != nil {
		put(out, path, t.id)
	} else if at := s.spec.idIn(t.of); at != nil {
		put(out, at, t.id)
		if s.spec.shape(props[at[0]]).kind == "integer" {
			out[at[0]] = json.Number(t.id)
		}
	}
	s.stamp(out, schema, t.thing, 0)
	if t.of.off {
		out["state"] = "ENABLED"
	}
	if t.of.stays && t.destroyed {
		out["state"] = "DESTROYED" // "A version may not leave this state once entered."
	} else if t.of.stays {
		delete(out, "destroyTime") // "Only present if state is DESTROYED."
		delete(out, "scheduledDestroyTime")
	}
	return out
}

// around is a thing in what its answer has around it.
func around(place []string, thing map[string]any) map[string]any {
	for _, name := range slices.Backward(place) {
		thing = map[string]any{name: thing}
	}
	return thing
}

// answerGoogle is what a write answers with: the thing, an operation, or nothing.
func (s *Standin) answerGoogle(header http.Header, o *operation, t *oneOfGoogle, verb string, e *Exchange) any {
	e.Status = 200
	end := func() {
		if verb == "delete" && t.of.stays {
			t.destroyed = true
		} else if verb == "delete" {
			delete(s.google, s.googleKey(t.of, t.values))
			delete(s.things, s.googleKey(t.of, t.values))
		}
	}
	switch {
	case !s.spec.works(o):
		thing := s.shownGoogle(t)
		end()
		switch {
		case verb == "delete":
			return map[string]any{}
		case ref(o.answer) == ref(t.of.get.answer):
			return around(t.of.wrap, thing)
		}
		out := asMap(s.spec.full(o.answer))
		if verb == "create" && t.of.made != nil {
			put(out, t.of.made, thing)
		}
		return out
	case s.Forgive[Waiting]:
		end()
		w := &working{schema: o.answer, verb: verb, on: t, name: "operations/1"}
		return s.operationGoogle(w, true)
	}
	header.Set("X-Ms-Retry-After-Ms", "1")
	w := &working{schema: o.answer, verb: verb, on: t, left: 1}
	w.poll, w.name = s.whereToAsk(o, t, len(s.ops)+1)
	t.work = w
	if w.poll == nil {
		w.left = 0
	}
	s.ops = append(s.ops, w)
	if w.poll == nil { // the document has no way to ask, so it is over
		s.endGoogle(w)
		return s.operationGoogle(w, true)
	}
	return s.operationGoogle(w, false)
}

func (s *Standin) endGoogle(w *working) {
	if w.on.work != w {
		return
	}
	w.on.work, w.on.was = nil, nil
	if w.verb == "delete" {
		delete(s.google, s.googleKey(w.on.of, w.on.values))
		delete(s.things, s.googleKey(w.on.of, w.on.values))
	}
}

// whereToAsk is the method of the document that shows an operation, and a new
// name for one that can be asked for there. An operation belongs to where the
// request went: one on an instance to its zone, and one in another API to the
// place of the thing.
func (s *Standin) whereToAsk(o *operation, t *oneOfGoogle, n int) (*route, string) {
	var best *route
	most := -1
	for _, r := range s.spec.routes {
		get := r.ops["GET"]
		if get == nil || ref(get.answer) != ref(o.answer) || len(r.names()) == 0 {
			continue
		}
		names, same := r.names(), 0
		if slices.ContainsFunc(names[:len(names)-1], func(name string) bool { return t.values[name] == "" }) {
			continue
		}
		for same < min(len(r.parts), len(o.route.parts)) && r.parts[same] == o.route.parts[same] {
			same++
		}
		if same > most || same == most && len(r.parts) < len(best.parts) {
			best, most = r, same
		}
	}
	if best == nil {
		return nil, "operation-" + strconv.Itoa(n)
	}
	return best, "operation-" + strconv.Itoa(n)
}

// pollAt is the path that an operation is asked for at.
func (s *Standin) pollAt(w *working) string {
	if w.poll == nil {
		return ""
	}
	names := w.poll.names()
	var out strings.Builder
	for _, p := range w.poll.parts {
		if name, ok := whole(p); ok && name == names[len(names)-1] {
			p = w.name
		} else if ok {
			p = w.on.values[name]
		}
		out.WriteString("/" + p)
	}
	return out.String()
}

func (s *Standin) goesGoogle(w *working, e *Exchange) any {
	e.Status = 200
	if w.left--; w.left >= 0 {
		return s.operationGoogle(w, false)
	}
	s.endGoogle(w)
	return s.operationGoogle(w, true)
}

// operationGoogle is an operation as the API shows it.
func (s *Standin) operationGoogle(w *working, over bool) any {
	props := s.spec.allProps(w.schema)
	if props["done"] != nil {
		out := map[string]any{"name": w.name, "metadata": map[string]any{"@type": "type.googleapis.com/google.example.Metadata"}}
		// "The name should be a resource name ending with operations/{unique_id}",
		// also where the path doesn't take it as a whole.
		at := strings.Split(s.pollAt(w), "/")
		if len(at) > 3 && at[1] == "dns" { // its paths begin with dns/v1
			at = at[1:]
		}
		if len(at) > 2 {
			if out["name"] = strings.Join(at[2:], "/"); at[1] == "b" {
				out["name"] = "projects/_/buckets/" + strings.Join(at[2:], "/")
			}
		}
		if over {
			out["done"] = true
			out["response"] = map[string]any{"@type": "type.googleapis.com/google.protobuf.Empty"}
			if w.verb != "delete" {
				thing := s.shownGoogle(w.on)
				thing["@type"] = "type.googleapis.com/google.example.Thing"
				out["response"] = thing
			}
		}
		return out
	}
	out := map[string]any{"status": "RUNNING"}
	if props["name"] != nil {
		out["name"] = w.name
	} else {
		out["id"] = w.name
	}
	if props["targetLink"] != nil {
		out["targetLink"] = "https://example.googleapis.com" + s.googleKey(w.on.of, w.on.values)
	}
	if props["targetId"] != nil && w.on.of.giver == ByAPI {
		out["targetId"] = w.on.id
	}
	if at := w.on.of.item.template; over && props["backupContext"] != nil && strings.Contains(at, "/backupRuns/") {
		out["targetLink"] = "https://example.googleapis.com/v1/projects/example/instances/example"
		out["backupContext"] = map[string]any{"backupId": w.on.id}
	}
	if over {
		out["status"] = "DONE"
	}
	return out
}
