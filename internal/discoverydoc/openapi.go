package discoverydoc

import (
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"

	uschema "github.com/ubiquex/ubx-provider-dynamic/internal/schema"
	"github.com/ubiquex/ubx-provider-dynamic/internal/typename"
)

// A Discovery document has what an OpenAPI document has, in other words. So it
// is translated, and everything behind that is the same code as for the other
// providers. What Google does in a way of its own is in Own.
//
// The document has the methods of each thing together: what gets, creates,
// changes and deletes it. So the translation has one path for a thing, which is
// where it is read, and its operations are there. The create is a POST on the
// collection, which is where it nearly always is. If Google sends one of them
// somewhere else, Own says where.

// OpenAPI is the document in the words of OpenAPI. An error is only for a
// document that contradicts itself.
func (d *Document) OpenAPI() (*openapi3.T, error) {
	x := &translation{doc: d, schemas: openapi3.Schemas{}, plain: map[string]bool{}, whole: map[string]bool{}}
	for _, name := range slices.Sorted(maps.Keys(d.Schemas)) {
		x.schemas[name] = &openapi3.SchemaRef{Value: openapi3.NewSchema()}
	}
	for name, raw := range d.Schemas {
		x.fill(x.schemas[name].Value, raw)
	}
	for name, s := range x.schemas { // the one for a thing itself, apart from the one inside others (noName)
		of := *s.Value
		of.Properties = maps.Clone(of.Properties)
		x.schemas[name] = of.NewRef()
	}
	x.out = &openapi3.T{
		OpenAPI:    "3.0.3",
		Info:       &openapi3.Info{Title: d.Name, Version: d.Revision},
		Paths:      openapi3.NewPaths(),
		Components: &openapi3.Components{Schemas: x.schemas},
		Extensions: map[string]any{extension: d.at()},
	}
	if err := x.walk("", d.Resources, nil); err != nil {
		return nil, fmt.Errorf("the document of %s: %w", d.Name, err)
	}
	for name := range x.whole {
		if x.plain[name] {
			return x.out, fmt.Errorf("the document of %s: the name in %s is a whole path for one thing and not for another", d.Name, name)
		}
		x.noName(name)
	}
	if err := x.policies(d.Resources); err != nil {
		return nil, fmt.Errorf("the document of %s: %w", d.Name, err)
	}
	return x.out, nil
}

// At is what is in front of every path of a translated document: the host of
// the API, and what its paths have in common. Two APIs can have the same path,
// and this tells them apart. For any other document it is "".
func At(doc *openapi3.T) string {
	at, _ := doc.Extensions[extension].(string)
	return at
}

func (d *Document) at() string {
	at := strings.TrimSuffix(d.RootURL, "/") + "/" + strings.Trim(d.ServicePath, "/")
	if d.RootURL == "" {
		at = d.BaseURL
	}
	if u, err := url.Parse(strings.TrimSuffix(at, "/")); err == nil {
		return "//" + u.Host + u.Path
	}
	return ""
}

type translation struct {
	doc     *Document
	out     *openapi3.T
	schemas openapi3.Schemas
	// plain and whole are the schemas whose name the user writes, and those whose
	// name is the whole path of the thing.
	plain, whole map[string]bool
}

func (x *translation) ref(name string) *openapi3.SchemaRef {
	if s := x.schemas[name]; s != nil {
		return &openapi3.SchemaRef{Ref: "#/components/schemas/" + name, Value: s.Value}
	}
	return openapi3.NewSchema().NewRef()
}

func (x *translation) schema(raw *rawSchema) *openapi3.SchemaRef {
	if raw == nil {
		return openapi3.NewSchema().NewRef()
	}
	if raw.Ref != "" {
		out := x.ref(raw.Ref)
		m := raw.marks()
		if out.Ref == "" || !m.output && !raw.ReadOnly && m.mutability() == nil {
			return out
		}
		// What a property says of itself isn't true of every other one with the
		// same schema.
		s := &openapi3.Schema{AllOf: openapi3.SchemaRefs{out}, Description: raw.Description}
		s.ReadOnly = m.output || raw.ReadOnly
		x.mark(s, m)
		return s.NewRef()
	}
	s := openapi3.NewSchema()
	x.fill(s, raw)
	return s.NewRef()
}

func (x *translation) mark(s *openapi3.Schema, m marks) {
	if how := m.mutability(); how != nil && !s.ReadOnly {
		s.Extensions = map[string]any{"x-ms-mutability": how}
	}
}

func (x *translation) fill(s *openapi3.Schema, raw *rawSchema) {
	s.Description, s.Format, s.Pattern, s.Deprecated = raw.Description, raw.Format, raw.Pattern, raw.Deprecated
	switch raw.Type {
	case "object":
		s.Type = &openapi3.Types{"object"}
		for name, p := range raw.Properties {
			one := x.schema(p)
			tag := isTag(name) && p.Type == "string"
			if tag { // nobody has to write what the last read says
				one.Value.Extensions = nil
				if !one.Value.ReadOnly {
					one.Value.ReadOnly, one.Value.Extensions = true, map[string]any{tagged: true}
				}
			}
			s.WithPropertyRef(name, one)
			if m := p.marks(); m.required && !m.output && !p.ReadOnly && !tag {
				s.Required = append(s.Required, name)
			}
		}
		slices.Sort(s.Required)
		if raw.AdditionalProperties != nil {
			s.AdditionalProperties.Schema = x.schema(raw.AdditionalProperties)
		}
	case "array":
		s.Type, s.Items = &openapi3.Types{"array"}, x.schema(raw.Items)
	case "string", "integer", "number", "boolean":
		// A number of 64 bits is a text here, as it is in the JSON.
		s.Type = &openapi3.Types{raw.Type}
		for _, e := range raw.Enum {
			s.Enum = append(s.Enum, e)
		}
	}
	m := raw.marks()
	s.ReadOnly = raw.ReadOnly || m.output
	x.mark(s, m)
}

// noName makes the name of a thing one that only the API sets. It is the whole
// path, and the user writes each part of that once.
//
// Where the same schema is inside another thing the name stays the user's: an
// intent has contexts in it, and only their names say which ones.
func (x *translation) noName(schema string) {
	s := x.schemas[schema].Value
	if p := s.Properties["name"]; p != nil && p.Value != nil {
		is := *p.Value
		is.ReadOnly, is.Extensions = true, nil
		s.Properties["name"] = is.NewRef()
	}
	s.Required = slices.DeleteFunc(slices.Clone(s.Required), func(n string) bool { return n == "name" })
}

func (x *translation) walk(at string, resources map[string]*rawResource, above map[string]*rawMethod) error {
	for _, name := range sortedKeys(resources) {
		r := resources[name]
		if r == nil {
			continue
		}
		if err := x.thing(name, r.Methods, above); err != nil {
			return fmt.Errorf("%s%s: %w", at, name, err)
		}
		if err := x.walk(at+name+".", r.Resources, r.Methods); err != nil {
			return err
		}
	}
	return nil
}

// thing puts the methods of one thing into the document. above are the methods
// of what it is in.
func (x *translation) thing(name string, methods, above map[string]*rawMethod) error {
	methods = usual(methods)
	if x.doc.Name == "serviceusage" {
		inProjects(methods)
	}
	get := methods["get"]
	if get == nil || get.Response == nil {
		return nil // nothing at all
	}
	path := pathOf(get)
	params := paramsOf(path)
	if !strings.HasSuffix(path, "}") {
		return nil // it can only be read
	}
	if last := params[len(params)-1]; known[last] == "api" && x.doc.Schemas[get.Response.Ref] != nil && x.named(x.doc.Schemas[get.Response.Ref], last) {
		// A device has a deviceId, and that isn't the ID that it is found with.
		params[len(params)-1] = strings.TrimSuffix(last, "_id")
		path = strings.TrimSuffix(path, last+"}") + params[len(params)-1] + "}"
	}
	item := x.out.Paths.Value(path)
	if item == nil {
		item = &openapi3.PathItem{}
		x.out.Paths.Set(path, item)
	}
	if item.Get != nil {
		return fmt.Errorf("two methods read %s", path)
	}
	item.Get = x.operation(get, "GET", path)
	on, off := switched(methods, path)
	if off != nil {
		methods["delete"] = off
		OwnOf(item.Get).Gone = goneIn(x.doc.Schemas[get.Response.Ref], "DISABLED")
	}
	if m := methods["destroy"]; methods["delete"] == nil && m != nil && pathOf(m) == path+":destroy" {
		// A version of a secret stays for ever as a number without a value.
		methods["delete"] = m
		OwnOf(item.Get).Gone = goneIn(x.doc.Schemas[get.Response.Ref], "DESTROYED")
	}
	if m := methods["delete"]; m != nil {
		item.Delete = x.operation(m, "DELETE", path)
	}
	for _, m := range []*rawMethod{get, methods["delete"]} {
		if m == nil {
			continue
		}
		own := OwnOf(item.Get)
		if m != get {
			own = OwnOf(item.Delete)
		}
		own.ifKnown(m, x.doc.Schemas[get.Response.Ref])
	}

	refer := ""
	defer func() { x.change(item, methods, path, params[len(params)-1], refer) }()

	create, _ := firstMethod(methods, "create", "insert")
	method, where := "POST", path[:strings.LastIndex(path, "/")]
	if create == nil {
		// createPolicy makes a policy, and createWebToken no enterprise.
		if create, _ = firstPrefixedMethod(methods, "create", "insert"); create != nil && pathOf(create) != where {
			create = nil
		}
	}
	if create == nil {
		// A secret has an addVersion, and its versions have no create.
		if add := above["add"+strings.ToUpper(name[:1])+singularize(name[1:])]; add != nil && add.HTTPMethod == "POST" && add.Response != nil && add.Response.Ref == get.Response.Ref && strings.HasPrefix(pathOf(add), path[:strings.LastIndex(where, "/")]+":") {
			create = add
		}
	}
	if create == nil {
		create = on
	}
	if create == nil {
		return nil
	}
	// A record of a DNS zone is at its name and its type, and is made above both.
	if at := pathOf(create); create.HTTPMethod == "POST" && at != where && strings.HasPrefix(path, at+"/{") {
		where = at
	}
	if create.HTTPMethod == "PUT" && pathOf(create) == path || create == on {
		method, where = "PUT", path
	}
	op := x.operation(create, method, where)
	own := OwnOf(op)
	x.body(op, own, create, get, params[len(params)-1])
	plain, whole := maps.Clone(x.plain), maps.Clone(x.whole)
	x.gives(own, create, get, params[len(params)-1])
	if item.Delete == nil { // there is no type for it, so its name is nobody's matter: a build is made and stays
		x.plain, x.whole = plain, whole
	}
	refer = own.Refer
	if m := create.Response; m != nil && own.Work == nil && m.Ref != get.Response.Ref {
		own.Secret = x.secret(m.Ref, get.Response.Ref, 2)
	}
	if own.Work != nil {
		op.Responses = answers(x.ref(get.Response.Ref)) // which is what there is when the work is done
	}
	if method == "PUT" {
		item.Put = op
		return nil
	}
	in := x.out.Paths.Value(where)
	if in == nil {
		in = &openapi3.PathItem{}
		x.out.Paths.Set(where, in)
	}
	if in.Post != nil {
		return fmt.Errorf("two methods create something at %s", where)
	}
	in.Post = op
	return nil
}

// switched has the two methods of a thing that nobody makes and that is switched
// on and off: a service is enabled for a project, and a bucket is added to
// Firebase. For the user it is there or not, like any other thing.
func switched(methods map[string]*rawMethod, path string) (on, off *rawMethod) {
	for _, made := range []string{"create", "insert", "delete", "destroy"} {
		if methods[made] != nil {
			return nil, nil
		}
	}
	for _, pair := range [][2]string{{"enable", "disable"}, {"addFirebase", "removeFirebase"}} {
		on, off = methods[pair[0]], methods[pair[1]]
		if on != nil && off != nil && pathOf(on) == path+":"+pair[0] && pathOf(off) == path+":"+pair[1] {
			return on, off
		}
	}
	return nil, nil
}

// inProjects writes projects/{project} where the paths of Service Usage have two
// parameters. "The EnableService and DisableService methods currently only support
// projects", and v1_id is no word for one.
func inProjects(methods map[string]*rawMethod) {
	for name, m := range methods {
		if rest, ok := strings.CutPrefix(m.FlatPath, "v1/{v1Id}/{v1Id1}/"); ok {
			is := *m
			is.FlatPath = "v1/projects/{projectsId}/" + rest
			methods[name] = &is
		}
	}
}

// goneIn says how a thing looks that is gone and can still be read, with the word
// for its state. If its secret wants a delay, a version has a time when it will be
// destroyed, and can't be used until then.
func goneIn(is *rawSchema, word string) map[string]string {
	out := map[string]string{}
	if is == nil {
		return out
	}
	if p := is.Properties["state"]; p != nil && slices.Contains(p.Enum, word) {
		out["state"] = word
	}
	if is.Properties["scheduledDestroyTime"] != nil {
		out["scheduledDestroyTime"] = ""
	}
	return out
}

// secret finds a secret in an answer that has the thing somewhere in it, beside
// the thing.
func (x *translation) secret(answer, thing string, deep int) string {
	is := x.doc.Schemas[answer]
	if is == nil || answer == thing || deep < 0 || strings.HasSuffix(answer, "Operation") {
		return ""
	}
	for _, name := range slices.Sorted(maps.Keys(is.Properties)) {
		p := is.Properties[name]
		if low := strings.ToLower(name); p.Type == "string" && (strings.HasSuffix(low, "secret") || strings.HasSuffix(low, "privatekey")) {
			return name
		}
		if in := x.secret(p.Ref, thing, deep-1); in != "" {
			return name + "." + in
		}
	}
	return ""
}

// usual has the methods of a thing under the names that they have nearly
// everywhere. Cloud SQL has a GetBackup, and Spanner deletes a database with
// dropDatabase.
func usual(methods map[string]*rawMethod) map[string]*rawMethod {
	out := maps.Clone(methods)
	for _, name := range slices.Sorted(maps.Keys(methods)) {
		for _, verb := range []string{"Get", "Create", "Delete"} {
			if low := strings.ToLower(verb); strings.HasPrefix(name, verb) && out[low] == nil {
				out[low] = methods[name]
			}
		}
		if strings.HasPrefix(name, "partialUpdate") && out["patch"] == nil {
			out["patch"] = methods[name]
		}
		if strings.HasPrefix(name, "Update") && out["patch"] == nil && out["update"] == nil {
			out["update"] = methods[name]
		}
	}
	if get := out["get"]; get != nil && out["delete"] == nil {
		for _, name := range slices.Sorted(maps.Keys(methods)) {
			if m := methods[name]; m != nil && m.HTTPMethod == "DELETE" && pathOf(m) == pathOf(get) {
				out["delete"] = m
			}
		}
	}
	return out
}

// operation is a method that stands at a path of the document.
func (x *translation) operation(m *rawMethod, method, path string) *openapi3.Operation {
	own := &Own{Query: map[string]string{}}
	if at := alongside(pathOf(m), path); m.HTTPMethod != method || at != path {
		own.Method, own.Path = m.HTTPMethod, at
	}
	op := &openapi3.Operation{OperationID: m.ID, Description: m.Description, Extensions: map[string]any{extension: own}}
	said := map[string]*rawParam{} // {+name} is the whole path, and says nothing of one part of it
	for name, p := range m.Parameters {
		if p != nil && p.Location == "path" && !strings.Contains(p.Pattern, "/") {
			said[uschema.ToSnakeCase(name)] = p
		}
	}
	for _, name := range paramsOf(path) {
		one := openapi3.NewPathParameter(name).WithSchema(openapi3.NewStringSchema())
		if p := said[name]; p != nil {
			one.Description, one.Schema.Value.Description, one.Schema.Value.Pattern = p.Description, p.Description, p.Pattern
		}
		op.Parameters = append(op.Parameters, &openapi3.ParameterRef{Value: one})
	}
	for _, name := range slices.Sorted(maps.Keys(m.Parameters)) {
		p := m.Parameters[name]
		if p == nil || p.Location != "query" {
			continue
		}
		if in := uschema.ToSnakeCase(name); own.Path != "" && slices.Contains(paramsOf(path), in) && !slices.Contains(paramsOf(own.Path), in) {
			own.Query[name] = in
		}
		if name == "requestId" {
			own.RequestID = name
		}
		q := openapi3.NewQueryParameter(name).WithDescription(p.Description).WithSchema(&openapi3.Schema{Type: &openapi3.Types{p.Type}, Description: p.Description, Pattern: p.Pattern})
		q.Required = p.Required
		op.Parameters = append(op.Parameters, &openapi3.ParameterRef{Value: q})
	}
	if m.Request != nil && method != "GET" && method != "DELETE" {
		op.RequestBody = body(x.ref(m.Request.Ref))
	}
	op.Responses = answers(nil)
	if m.Response != nil {
		op.Responses = answers(x.ref(m.Response.Ref))
		own.Work = x.work(m)
	}
	return op
}

// file is the schema for a body that isn't JSON. "This message can be used both
// in streaming and non-streaming API methods in the request as well as the
// response", for "an HTML page" and the like: the body is the bytes, and none of
// the properties of the schema is in it.
const file = "HttpBody"

func content(s *openapi3.SchemaRef) openapi3.Content {
	media := "application/json"
	if strings.HasSuffix(s.Ref, file) {
		media = "application/octet-stream"
	}
	return openapi3.Content{media: openapi3.NewMediaType().WithSchemaRef(s)}
}

// alongside is a path with the names that another one has for the parameters in
// the same places. The pools of agents are read at {projectsId} and made at
// {projectId}.
func alongside(path, other string) string {
	parts, of := strings.Split(path, "/"), strings.Split(other, "/")
	for i := range min(len(parts), len(of)) {
		if strings.HasPrefix(parts[i], "{") && strings.HasPrefix(of[i], "{") {
			parts[i] = of[i][:strings.Index(of[i], "}")+1] + parts[i][strings.Index(parts[i], "}")+1:]
		} else if parts[i] != of[i] {
			break
		}
	}
	return strings.Join(parts, "/")
}

func body(s *openapi3.SchemaRef) *openapi3.RequestBodyRef {
	return &openapi3.RequestBodyRef{Value: openapi3.NewRequestBody().WithContent(content(s))}
}

func answers(s *openapi3.SchemaRef) *openapi3.Responses {
	r := openapi3.NewResponse().WithDescription("OK")
	if s != nil {
		r = r.WithContent(content(s))
	}
	return openapi3.NewResponses(openapi3.WithStatus(200, &openapi3.ResponseRef{Value: r}))
}

// work says how one sees that an operation has ended, if the answer to a method
// is one.
func (x *translation) work(m *rawMethod) *Work {
	is := x.doc.Schemas[m.Response.Ref]
	if m.HTTPMethod == "GET" || is == nil || !strings.HasSuffix(m.Response.Ref, "Operation") {
		return nil
	}
	if is.Properties["done"] != nil && is.Properties["name"] != nil {
		w := &Work{Done: true, Named: "name"}
		if w.Version = typename.Version("//" + pathOf(m)); w.Version == "" {
			return x.asked(w, m) // storage has the version in front of every path
		}
		if before, _, ok := strings.Cut(strings.TrimPrefix(pathOf(m), "/"), "/"+w.Version+"/"); ok { // dns/v1/projects
			defer func() { w.Version = before + "/" + w.Version }()
		}
		// The folders of v2 have their operations in v1.
		var versions []string
		for _, path := range x.asked(&Work{}, m).Paths {
			versions = append(versions, typename.Version("//"+path))
		}
		if len(versions) > 0 && !slices.Contains(versions, w.Version) {
			w.Version = slices.Min(versions)
		}
		return w
	}
	if is.Properties["status"] == nil {
		return nil
	}
	w := &Work{Named: "name"}
	if is.Properties["name"] == nil {
		w.Named = "id"
	}
	return x.asked(w, m)
}

// asked finds where one can ask for the work of m.
func (x *translation) asked(w *Work, m *rawMethod) *Work {
	var find func(map[string]*rawResource)
	find = func(in map[string]*rawResource) {
		for _, name := range sortedKeys(in) {
			if in[name] == nil {
				continue
			}
			if get := in[name].Methods["get"]; get != nil && get.Response != nil && get.Response.Ref == m.Response.Ref {
				w.Paths = append(w.Paths, pathOf(get))
			}
			find(in[name].Resources)
		}
	}
	find(x.doc.Resources)
	// The nearest one is where the request went: an operation of a zone for what
	// is in a zone.
	at := strings.Split(pathOf(m), "/")
	near := func(path string) (n int) {
		for i, s := range strings.Split(path, "/") {
			if i >= len(at) || at[i] != s {
				break
			}
			n++
		}
		return n
	}
	slices.SortStableFunc(w.Paths, func(a, b string) int { return near(b) - near(a) })
	return w
}

// body finds the thing in the body of a create, if the body is around it.
func (x *translation) body(op *openapi3.Operation, own *Own, create, get *rawMethod, param string) {
	if create.Request == nil || create.Request.Ref == get.Response.Ref || strings.HasSuffix(create.Request.Ref, file) {
		return
	}
	takes := x.doc.Schemas[create.Request.Ref]
	if takes == nil {
		return
	}
	for _, name := range slices.Sorted(maps.Keys(takes.Properties)) {
		if takes.Properties[name].Ref == get.Response.Ref {
			own.In = name
		}
	}
	parents := paramsOf(pathOf(get))
	parents = parents[:len(parents)-1]
	var texts []string
	for name, p := range takes.Properties {
		// The thing itself can have the same name, and what it is in has an ID too.
		if p.Type == "string" && !slices.Contains(parents, uschema.ToSnakeCase(name)) {
			texts = append(texts, name)
		}
	}
	own.ID = theID(texts, param, x.name(get))
	if own.ID == "name" || own.In == "" && x.name(get) == nil {
		own.ID = ""
	}
	if own.In == "" {
		if create.Response != nil && create.Response.Ref == get.Response.Ref && !x.common(create.Request.Ref, x.doc.Schemas[get.Response.Ref]) {
			// The answer is the thing, and has nothing of what the request says. So
			// the API never shows that: the value of a version of a secret.
			all := *x.schemas[create.Request.Ref].Value
			all.Properties = maps.Clone(all.Properties)
			delete(all.Properties, own.ID)
			for name, p := range all.Properties {
				all.Properties[name] = (&openapi3.Schema{AllOf: openapi3.SchemaRefs{p}, Description: p.Value.Description, Extensions: map[string]any{"x-ms-mutability": marks{input: true, immutable: true}.mutability()}}).NewRef()
			}
			op.RequestBody = body(all.NewRef())
			return
		}
		if own.ID != "" {
			all := *x.schemas[create.Request.Ref].Value
			all.Properties = maps.Clone(all.Properties)
			delete(all.Properties, own.ID)
			all.Required = slices.DeleteFunc(slices.Clone(all.Required), func(n string) bool { return n == own.ID })
			op.RequestBody = body(all.NewRef())
		}
		return
	}
	thing := x.schemas[get.Response.Ref].Value
	all := *thing
	all.Properties = maps.Clone(thing.Properties)
	all.Required = slices.Clone(thing.Required)
	for _, name := range slices.Sorted(maps.Keys(takes.Properties)) {
		p := takes.Properties[name]
		m := p.marks()
		if name == own.In || name == own.ID || all.Properties[name] != nil || inPath(name, paramsOf(pathOf(get))) || choice[name] || strings.HasPrefix(p.Description, "Deprecated") {
			continue
		}
		own.Beside = append(own.Beside, name)
		all.Properties[name] = x.schema(p)
		if m.required {
			all.Required = append(all.Required, name)
		}
	}
	op.RequestBody = body(all.NewRef())
}

// common is that a request and a thing have a property with the same name, or
// that the thing has the request in it, as an answer of a portal of Apigee has.
func (x *translation) common(request string, thing *rawSchema) bool {
	if thing == nil {
		return true
	}
	for name := range x.doc.Schemas[request].Properties {
		if thing.Properties[name] != nil {
			return true
		}
	}
	for _, p := range thing.Properties {
		if p.Ref == request {
			return true
		}
	}
	return false
}

// inPath is that a property beside the thing says what the path says already,
// as the parent and the project do.
func inPath(name string, params []string) bool {
	is := uschema.ToSnakeCase(name)
	return name == "parent" || slices.ContainsFunc(params, func(p string) bool {
		return strings.TrimSuffix(p, "_id") == strings.TrimSuffix(is, "_id")
	})
}

// choice has the properties beside a thing that say how to make it, or what to
// answer, and that nobody can see later.
var choice = map[string]bool{"validateOnly": true, "requestId": true, "responseView": true, "requestMetadata": true, "createMask": true}

// gives finds who gives the thing its ID, and how the create takes it.
//
// Google has written down how its APIs do that. "Management plane resources must
// allow users to specify resource IDs on creation", and the ID is then a
// parameter of the query (https://google.aip.dev/133). The name of the thing is
// its whole path, and only the API writes it (https://google.aip.dev/122).
//
// An API that is older than that takes a name in the body. It can be the ID
// alone, as in compute, or the whole path, as in Cloud Tasks. If the text at the
// name says neither that the user writes it nor what it is, and there is no
// other place for the ID, the API makes one up.
func (x *translation) gives(own *Own, create, get *rawMethod, param string) {
	schema, name := get.Response.Ref, x.name(get)
	is := x.doc.Schemas[schema]
	whole := func(who string) {
		// "The name field is ignored" on a create, says https://google.aip.dev/133,
		// and some descriptions say that it is required all the same.
		own.Name = own.Name || who == "user" && own.In == "" && name != nil && name.marks().required && create.HTTPMethod != "PUT" && create.Request != nil && create.Request.Ref == schema
		own.Gives, x.whole[schema] = who, name != nil
		if who == "api" {
			own.At = []string{"name"}
		}
	}
	var query []string
	for q, p := range create.Parameters {
		if p != nil && p.Location == "query" {
			query = append(query, q)
			if p.Required || q == "parent" || q == "parentId" && !writable(is, "parent") {
				own.Query[q] = uschema.ToSnakeCase(q)
			}
		}
	}
	if said, ok := knownIn[schema]; ok {
		if own.Gives = said[0]; said[1] != "" {
			own.At = strings.Split(said[1], ".")
		}
		return
	}
	if own.ID != "" || create.HTTPMethod == "PUT" || strings.HasPrefix(pathOf(create), pathOf(get)+":") {
		whole("user")
		return
	}
	if id := theID(query, param, name); id != "" {
		own.Query[id] = param
		whole("user")
		return
	}
	paths := strings.Contains(get.Path, "{+") // so the name of a thing is its path
	for n := range is.Properties {
		// The ID of a project is beside its name, and so is that of a version of
		// App Engine, whose name only the API writes.
		if id := uschema.ToSnakeCase(n); known[param] == "" && writable(is, n) && (id == param && (paths || strings.Contains(is.Properties[n].Description, "user-assigned")) || id == "id" && name != nil && name.ReadOnly) {
			own.Gives, own.At = "user", []string{n}
			return
		}
	}
	if name == nil || !paths && own.In == "" && (strings.HasSuffix(param, "_id") && (is.Properties["id"] != nil || x.named(is, param))) {
		x.reference(own, get, param)
		return
	}
	takes := is
	if create.Request != nil && own.In == "" {
		takes = x.doc.Schemas[create.Request.Ref]
	}
	text, m := name.Description, name.marks()
	who := known[param]
	switch {
	case who != "":
	case !paths && !strings.Contains(get.path(), "{project") && x.doc.Name == "compute":
		who = "api"                                      // what belongs to an organization has a number for a name
		if strings.HasPrefix(schema, "SecurityPolicy") { // and this one has it only as the id
			own.Gives, own.At = who, []string{"id"}
			return
		}
	case !paths || strings.Contains(text, "aller-specified") || strings.Contains(text, "lient-assigned"):
		who = "user"
	case name.ReadOnly || m.output || madeUp.MatchString(text) || takes == nil || takes.Properties["name"] == nil:
		who = "api"
	case m.required || saysUser.MatchString(text) || own.In != "" || x.doc.Name == "apigee":
		who = "user"
	default:
		who = "api"
	}
	switch {
	case !paths && who == "api":
		own.Gives, own.At = who, []string{"name"}
	case who == "api":
		whole(who)
	case paths && wholePath(text):
		own.Name = true
		whole(who)
	default:
		own.Gives, own.At = who, []string{"name"}
		x.plain[schema] = true
	}
}

// known has the IDs that a text says nothing about, or the wrong thing, by the
// parameter. The guide of the API says who makes them.
var known = map[string]string{
	"attachment_id":         "api",
	"debug_token_id":        "api", // firebase.google.com/docs/reference/appcheck/rest/v1/projects.apps.debugTokens
	"specialist_pool_id":    "api",
	"device_id":             "api", // its name says so, and its deviceId doesn't
	"service_account_id":    "api", // the address, which is made from the accountId
	"archive_deployment_id": "api", // gcloud apigee archives deploy takes none
}

// knownIn is the same for things that have the ID in a place that nothing says,
// by the schema of the thing: who gives it, and where the body or the answer to
// the create has it.
var knownIn = map[string][2]string{
	// "Get a developer: name: organizations/{org}/developers/{developer_email}", and of
	// the developerId that it isn't "guaranteed to stay the same over time".
	"GoogleCloudApigeeV1Developer": {"user", "email"},
	// "Creates a custom consumer key and secret", and the path of a key ends in
	// its consumerKey.
	"GoogleCloudApigeeV1DeveloperAppKey": {"user", "consumerKey"},
	"GoogleCloudApigeeV1AppGroupAppKey":  {"user", "consumerKey"},
	// The answer to a create of Kafka's registry has "the unique identifier of the
	// schema", and that isn't the number of the version.
	"SchemaVersion": {"unsaid", ""},
	// The answer has the certificate of the server too.
	"SslCert": {"api", "clientCert.certInfo.sha1Fingerprint"},
}

func writable(s *rawSchema, name string) bool {
	p := s.Properties[name]
	return p != nil && !p.ReadOnly && !p.marks().output && !madeUp.MatchString(p.Description)
}

// named is that a thing has a property with the name of the parameter.
func (x *translation) named(s *rawSchema, param string) bool {
	for n := range s.Properties {
		if uschema.ToSnakeCase(n) == param {
			return true
		}
	}
	return false
}

// name is the name of a thing, or nil if it has none that is a text.
func (x *translation) name(get *rawMethod) *rawSchema {
	is := x.doc.Schemas[get.Response.Ref]
	if is == nil || is.Properties["name"] == nil || is.Properties["name"].Type != "string" {
		return nil
	}
	return is.Properties["name"]
}

// reference is for BigQuery, where a thing has its ID, and its parents, in a
// property of its own: datasetReference.datasetId.
func (x *translation) reference(own *Own, get *rawMethod, param string) {
	is := x.doc.Schemas[get.Response.Ref]
	for _, name := range slices.Sorted(maps.Keys(is.Properties)) {
		in := x.doc.Schemas[is.Properties[name].Ref]
		if !strings.HasSuffix(name, "Reference") || in == nil {
			continue
		}
		for id := range in.Properties {
			if uschema.ToSnakeCase(id) == param && strings.HasPrefix(id, strings.TrimSuffix(name, "Reference")) {
				own.Gives, own.At, own.Refer = "user", []string{name, id}, name
				x.refer(get.Response.Ref, name, paramsOf(pathOf(get)))
			}
		}
	}
}

// refer makes the parents in such a property ones that only the API sets. The
// user writes them once, for the path.
func (x *translation) refer(schema, name string, params []string) {
	thing := x.schemas[schema].Value
	is := *thing.Properties[name].Value
	is.Properties, is.Required = maps.Clone(is.Properties), nil
	for id, p := range is.Properties {
		if slices.Contains(params[:len(params)-1], uschema.ToSnakeCase(id)) {
			one := *p.Value
			one.ReadOnly = true
			is.Properties[id] = one.NewRef()
		}
	}
	thing.Properties[name] = is.NewRef()
}

// madeUp is that the text at a name says that the API makes the ID.
var madeUp = regexp.MustCompile(`(?i)output ?only|(assigned|generated|created|managed|chosen|determined|set) (internally |automatically )?by (the )?(server|service|system|cloud|api|google)|(server|system|service|auto)[- ]?(assigned|generated)|(is|are) (automatically |auto )?generated|generated (numeric )?id|automatically assigned|is ignored when|field is ignored|must not be set|should not be specified|assigns a unique name`)

// saysUser is that it says that the user does.
var saysUser = regexp.MustCompile(`(?i)can be specified|may contain|must (begin|start|be (one of|of the form|unique|in the format))|after you create|provided by the client|specified for the|values are of the form|user-specified|PIPELINE_ID`)

// wholePath is that a text shows a name as a path.
func wholePath(text string) bool {
	return !strings.Contains(text, "lient-assigned") && (asPath.MatchString(text) || strings.Contains(text, "esource name"))
}

var asPath = regexp.MustCompile(`[a-z][A-Za-z0-9]*/[\[{<*$A-Z]|projects/`)

// theID is the one of names that has the ID of a thing whose parameter is param:
// the one that is called like it, or like the end of it. A role is in roles/{role_id} and
// its ID is roleId, and a template is in deidentifyTemplates/{} and its ID is
// templateId.
func theID(names []string, param string, name *rawSchema) string {
	names = slices.DeleteFunc(slices.Clone(names), func(n string) bool { return n == "requestId" })
	slices.Sort(names)
	words := strings.Split(strings.TrimSuffix(param, "_id"), "_")
	for i := range words {
		want := strings.Join(words[i:], "_")
		for _, n := range names {
			is := uschema.ToSnakeCase(n)
			if is == want+"_id" || is == want+"_name" || i == 0 && is == want {
				if name != nil && strings.Contains(name.Description, "EMAIL") {
					return "" // the ID of an account is its address, which the API makes from this
				}
				return n
			}
		}
	}
	var other []string
	for _, n := range names {
		if n == "name" && (name == nil || name.ReadOnly) || strings.HasSuffix(n, "Id") && !notID[n] {
			other = append(other, n)
		}
	}
	if len(other) == 1 {
		return other[0]
	}
	return ""
}

var notID = map[string]bool{"requestId": true, "locationId": true, "projectId": true, "accountId": true,
	"parentId": true, "clientOperationId": true, "externalId": true, "replaceJobId": true}

// pathOf is the path of a method, with a slash in front. Its parameters have
// names that a user can write: {locationsId} is the location, and {servicesId}
// is the service_id. If the method has names of its own for them, as compute and
// Cloud SQL do, those are the names.
func pathOf(m *rawMethod) string {
	flat, named := strings.Split(m.path(), "/"), strings.Split(m.Path, "/")
	seen := map[string]int{}
	var above string
	for i, s := range flat {
		open := strings.Index(s, "{")
		if open < 0 {
			above = s
			continue
		}
		shut := strings.Index(s, "}")
		name := s[open+1 : shut]
		last := i == len(flat)-1
		if len(named) == len(flat) && strings.HasPrefix(named[i], "{") {
			name = strings.Trim(named[i][:strings.Index(named[i], "}")], "{+")
		}
		if one := strings.Join(typename.Words(above), "_"); above != "" && strings.HasPrefix(name, above) && strings.HasPrefix(name[len(above):], "Id") {
			name = one + "_id"
			if containers[above] && !last {
				name = one
			}
		}
		name = uschema.ToSnakeCase(name)
		if seen[name]++; seen[name] > 1 {
			name = fmt.Sprintf("%s%d", name, seen[name])
		}
		flat[i] = s[:open] + "{" + name + s[shut:]
	}
	return "/" + strings.Join(flat, "/")
}

// finds has the parameters of the query that say which thing is meant, together
// with its ID. Most of the others with the name of a property say which state of
// it: with the generation of an object, somebody else's new one would look as if it
// were gone.
var finds = map[string]bool{"host": true, "riskAssessmentType": true, "legacyAppEngineCron": true}

// containers are the collections that a thing is in, and whose members everybody
// knows by one word.
var containers = map[string]bool{"projects": true, "locations": true, "regions": true, "zones": true, "organizations": true, "folders": true, "billingAccounts": true}

func paramsOf(path string) []string {
	var out []string
	for s := range strings.SplitSeq(path, "/") {
		if strings.HasPrefix(s, "{") && strings.HasSuffix(s, "}") {
			out = append(out, s[1:len(s)-1])
		}
	}
	return out
}
