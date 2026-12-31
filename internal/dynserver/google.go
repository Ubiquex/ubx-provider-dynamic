package dynserver

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/ubiquex/ubx-provider-dynamic/internal/discoverydoc"
	"github.com/ubiquex/ubx-provider-dynamic/internal/resourcemap"
	"github.com/ubiquex/ubx-provider-dynamic/internal/restexec"
	uschema "github.com/ubiquex/ubx-provider-dynamic/internal/schema"
)

// This file has what only the APIs of Google do. discoverydoc.Own says of each
// operation what it is, and it is empty for every other provider.

// changes are the operations that change a thing. A PUT is the way to change
// one at most APIs, and some of Google make it with one.
func (rt *ResourceType) changes(doc *openapi3.T) (patch, put *openapi3.Operation) {
	item := doc.Paths.Find(rt.ReadPath)
	if item == nil {
		return nil, nil
	}
	if discoverydoc.At(doc) != "" && item.Put == rt.CreateOperation {
		return item.Patch, nil
	}
	return item.Patch, item.Put
}

// whereIs has the values for the path of a thing.
func (rt *ResourceType) whereIs(state tftypes.Value) (map[string]string, error) {
	params, err := extractStringAttrs(state, rt.PathParams, rt.PathParamAttr)
	if err != nil {
		return nil, err
	}
	var m map[string]tftypes.Value
	for _, op := range []*openapi3.Operation{rt.ReadOperation, rt.DeleteOperation} {
		for _, q := range discoverydoc.OwnOf(op).If {
			if m == nil && state.As(&m) != nil {
				return params, nil
			}
			if v, err := attrToString(m[uschema.ToSnakeCase(q)]); err == nil && v != "" {
				params["?"+q] = v
			}
		}
	}
	return params, nil
}

// withQuery adds to a query what is in the attributes.
func withQuery(query string, own *discoverydoc.Own, params map[string]string) string {
	if len(own.Query)+len(own.If) == 0 {
		return query
	}
	values, _ := url.ParseQuery(query) // it comes from url.Values
	for name, param := range own.Query {
		values.Set(name, params[param])
	}
	for _, name := range own.If {
		if v := params["?"+name]; v != "" {
			values.Set(name, v)
		}
	}
	return values.Encode()
}

// sameRequest gives a request an ID, if the API takes one. It "can be used to
// identify duplicate requests": the second attempt with the same one gets the
// answer of the first, and does nothing.
// https://cloud.google.com/compute/docs/reference/rest/v1/instances/insert
func sameRequest(op *openapi3.Operation, path string) (string, bool) {
	name := discoverydoc.OwnOf(op).RequestID
	if name == "" {
		return path, false
	}
	var b [16]byte
	rand.Read(b[:])                             // it never fails
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80 // a UUID of version 4, RFC 9562
	mark := "?"
	if strings.Contains(path, "?") {
		mark = "&"
	}
	return fmt.Sprintf("%s%s%s=%x-%x-%x-%x-%x", path, mark, name, b[:4], b[4:6], b[6:8], b[8:10], b[10:]), true
}

// changesLater is that the API can change a thing and this provider can't send
// that yet. Nothing is fixed at creation then, and nothing is to be replaced for a
// change of it: that would delete a database to give it a label.
func (rt *ResourceType) changesLater() bool {
	return len(rt.Updates) == 0 && discoverydoc.OwnOf(rt.ReadOperation).Later
}

func (rt *ResourceType) later() string {
	return fmt.Sprintf("The API can change a %s, and this version of the provider can't send that. Nothing was sent. "+
		"To replace it instead, destroy it and create it again, which loses what is in it.", rt.TypeName)
}

// inBoth is that a create of Google wants a value in its query and the thing has
// it too, as a folder has its parent. A read shows it then.
func (rt *ResourceType) inBoth(attr string) bool {
	_, shown := resourcemap.ResponseSchema(rt.ReadOperation)
	for q := range discoverydoc.OwnOf(rt.CreateOperation).Query {
		if uschema.ToSnakeCase(q) == attr && propertiesOf(shown)[q] != nil && !slices.Contains(rt.inPath(), attr) {
			return true
		}
	}
	return false
}

// around is the body of a create as the API wants it: the thing with its whole
// name, or in the property that it belongs in, beside its ID.
func (rt *ResourceType) around(op *openapi3.Operation, body map[string]any, params map[string]string) (map[string]any, error) {
	own := discoverydoc.OwnOf(op)
	if own.Name {
		at, err := restexec.BuildPath(rt.ReadPath, params, rt.PathParams[len(rt.PathParams)-1])
		if err != nil {
			return nil, err
		}
		name, err := url.PathUnescape(strings.TrimPrefix(at, "/"))
		if err != nil {
			return nil, err
		}
		body["name"] = name[strings.Index(name, "/")+1:] // without the version
	}
	if op.RequestBody == nil && discoverydoc.OwnOf(op).Query != nil && len(body) == 0 {
		return nil, nil // everything is in the query
	}
	if own.Refer != "" {
		ref, _ := body[own.Refer].(map[string]any)
		for _, param := range rt.PathParams[:len(rt.PathParams)-1] {
			if name := camel(param); ref != nil && at(rt.Names, []string{uschema.ToSnakeCase(own.Refer), param}) != nil {
				ref[name] = params[param]
			}
		}
	}
	if own.In != "" {
		thing := maps.Clone(body)
		body = map[string]any{own.In: thing}
		for _, name := range own.Beside {
			if v, ok := thing[name]; ok {
				body[name] = v
				delete(thing, name)
			}
		}
	}
	if own.ID != "" {
		body[own.ID] = params[rt.PathParams[len(rt.PathParams)-1]]
	}
	return body, nil
}

func camel(name string) string {
	words := strings.Split(name, "_")
	for i, w := range words[1:] {
		if w != "" {
			words[i+1] = strings.ToUpper(w[:1]) + w[1:]
		}
	}
	return strings.Join(words, "")
}

// lastOf is the ID in the name of a thing, which is its whole path without the
// version, or "" if v isn't that. An ID can have slashes in it, as the type of
// a metric does.
func lastOf(rt *ResourceType, v string) string {
	if discoverydoc.OwnOf(rt.CreateOperation).Gives == "" {
		return ""
	}
	read := strings.Split(strings.Trim(rt.ReadPath, "/"), "/")
	parts := strings.Split(strings.Trim(v, "/"), "/")
	for len(read) > 1 {
		read = read[1:]
		if last := len(read) - 1; len(parts) >= len(read) && slices.EqualFunc(parts[:last], read[:last], func(is, of string) bool { return is == of || strings.HasPrefix(of, "{") }) && !strings.HasPrefix(read[0], "{") {
			return strings.Join(parts[last:], "/")
		}
	}
	return ""
}

// idIn is the ID in the answer to a create. An operation has a name too, and
// that isn't the one of the thing.
func (rt *ResourceType) idIn(a answer) string {
	if a.work() != nil {
		return ""
	}
	return rt.given.from(rt, a.body)
}

func (a answer) work() *discoverydoc.Work { return discoverydoc.OwnOf(a.op).Work }

// workAt is where one asks how the work goes on, or "" if the answer doesn't
// say what it is called.
func (a answer) workAt() string {
	w := a.work()
	name := text(a.body, w.Named)
	if name == "" {
		return ""
	}
	if w.Version != "" {
		return "/" + w.Version + "/" + name // operations/123, or projects/p/locations/l/operations/123
	}
	params := maps.Clone(a.params)
	for _, path := range w.Paths {
		in := pathParams(path)
		params[in[len(in)-1]] = name[strings.LastIndex(name, "/")+1:]
		if at, err := restexec.BuildPath(path, params); err == nil {
			return at
		}
	}
	return ""
}

func pathParams(path string) []string {
	var out []string
	for s := range strings.SplitSeq(path, "/") {
		if strings.HasPrefix(s, "{") {
			out = append(out, strings.Trim(s, "{}"))
		}
	}
	return out
}

// worked is ended for an operation of Google. The answer to the write can say
// that it is over already.
func (s *Server) worked(ctx context.Context, rt *ResourceType, a answer) (known bool, result any, err error) {
	at, body := a.workAt(), a.body
	first := true
	err = s.until(ctx, nil, func() (bool, http.Header, error) {
		header := a.header
		if !first {
			if at == "" {
				return false, nil, errUnsaid{errors.New("the answer doesn't say what the operation is called")}
			}
			var err error
			if _, body, header, err = rt.ask(ctx, nil, restexec.Call{Method: "GET", Path: at}); err != nil && restexec.IsTerminal(err) {
				return false, nil, errUnsaid{err} // that nobody may see it says nothing about the work
			} else if err != nil {
				return false, header, nil
			}
		}
		first = false
		done, failed := over(a.work(), body)
		if failed != "" {
			return false, nil, failure{failed}
		}
		return done, header, nil
	})
	if errors.As(err, new(errUnsaid)) {
		return false, nil, nil // the thing itself can still say it
	}
	return err == nil, madeBy(body), err
}

// over is whether an operation has ended, and why it failed if it did. One that
// has ended and has an error has failed.
func over(w *discoverydoc.Work, body any) (done bool, failed string) {
	m, _ := body.(map[string]any)
	if w.Done {
		done, _ = m["done"].(bool)
	} else {
		done = strings.EqualFold(text(m, "status"), "DONE")
	}
	if !done {
		return false, ""
	}
	e, _ := m["error"].(map[string]any)
	if len(e) == 0 {
		return true, ""
	}
	var texts []string
	list, _ := e["errors"].([]any)
	for _, one := range list {
		if why := strings.Trim(text(one, "code")+": "+text(one, "message"), ": "); why != "" {
			texts = append(texts, why)
		}
	}
	return true, cmp.Or(text(e, "message"), strings.Join(texts, "\n"), whyFailed("The operation failed", body))
}

// madeBy is what an operation says that it made. The state isn't from this, only
// the ID that the API gave.
func madeBy(body any) any {
	m, _ := body.(map[string]any)
	if thing := m["response"]; thing != nil {
		return thing
	}
	if backup, ok := m["backupContext"].(map[string]any); ok { // the target is the instance
		return map[string]any{"id": backup["backupId"]}
	}
	if link := text(m, "targetLink"); link != "" {
		return map[string]any{"name": link[strings.LastIndex(link, "/")+1:], "id": m["targetId"]}
	}
	return nil
}
