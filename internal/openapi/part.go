package openapi

import (
	"encoding/json"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"

	"net/url"

	"github.com/getkin/kin-openapi/openapi3"
)

// LoadPart loads a Swagger document of which only some paths are used, and gives
// it back as it is written into a snapshot. What only the other paths need isn't
// in it, and neither are the examples. Every file, the ones behind references
// too, is read with read.
//
// The files are joined before they are parsed. The parser itself makes a copy of
// a definition for each reference to another file, and the network files of
// Azure refer to each other so often that it doesn't come to an end.
func LoadPart(source string, read func(url string) ([]byte, error), keep func(path string) bool) ([]byte, *openapi3.T, error) {
	main, err := url.Parse(source)
	if err != nil {
		return nil, nil, err
	}
	j := &join{read: read, files: map[string]map[string]any{}, names: map[target]string{}}
	doc, err := j.file(main.String())
	if err != nil {
		return nil, nil, err
	}
	if doc["swagger"] == nil {
		return nil, nil, fmt.Errorf("%s isn't a Swagger 2.0 document", source)
	}
	paths, _ := doc["paths"].(map[string]any)
	maps.DeleteFunc(paths, func(p string, _ any) bool { return !keep(p) })
	joined, err := j.join(main.String(), doc)
	if err != nil {
		return nil, nil, fmt.Errorf("%s: %w", source, err)
	}
	raw, err := json.Marshal(joined)
	if err != nil {
		return nil, nil, err
	}
	parsed, err := Parse(raw, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("%s: %w", source, err)
	}
	if raw, err = json.Marshal(parsed); err != nil {
		return nil, nil, err
	}
	// The same bytes that a provider reads later.
	parsed, err = Parse(raw, nil)
	return raw, parsed, err
}

// target is a place in a file that something refers to.
type target struct{ file, at string }

// kind is where the target goes in the joined document.
func (t target) kind() string {
	kind, _, _ := strings.Cut(strings.TrimPrefix(t.at, "/"), "/")
	if kind == "parameters" || kind == "responses" {
		return kind
	}
	return "definitions"
}

type join struct {
	read  func(string) ([]byte, error)
	files map[string]map[string]any
	names map[target]string
}

func (j *join) file(at string) (map[string]any, error) {
	if doc := j.files[at]; doc != nil {
		return doc, nil
	}
	raw, err := j.read(at)
	if err != nil {
		return nil, err
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("%s: %w", at, err)
	}
	j.files[at] = doc
	return doc, nil
}

func (j *join) find(t target) (any, error) {
	doc, err := j.file(t.file)
	if err != nil {
		return nil, err
	}
	var v any = doc
	for step := range strings.SplitSeq(strings.TrimPrefix(t.at, "/"), "/") {
		in, _ := v.(map[string]any)
		if v = in[strings.NewReplacer("~1", "/", "~0", "~").Replace(step)]; v == nil {
			return nil, fmt.Errorf("%s has nothing at %s", t.file, t.at)
		}
	}
	return v, nil
}

func resolve(from, ref string) (target, error) {
	base, err := url.Parse(from)
	if err != nil {
		return target{}, err
	}
	to, err := base.Parse(ref)
	if err != nil {
		return target{}, err
	}
	at := to.Fragment
	to.Fragment, to.RawFragment = "", ""
	return target{to.String(), at}, nil
}

// join makes one document of the paths of doc and everything that they need.
func (j *join) join(main string, doc map[string]any) (map[string]any, error) {
	var todo []target
	need := func(t target) {
		if _, ok := j.names[t]; !ok {
			j.names[t] = ""
			todo = append(todo, t)
		}
	}
	paths := doc["paths"]
	if err := refer(main, paths, need); err != nil {
		return nil, err
	}
	for len(todo) > 0 {
		t := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		v, err := j.find(t)
		if err != nil {
			return nil, err
		}
		if err := refer(t.file, v, need); err != nil {
			return nil, err
		}
		// Nothing refers to the choices of a discriminator. They refer to it.
		children, err := j.madeFrom(t)
		if err != nil {
			return nil, err
		}
		for _, child := range children {
			if s, _ := v.(map[string]any); s["discriminator"] != nil || j.choice(t) {
				need(child)
			}
		}
	}

	// A definition of the document itself keeps its name, and then the others
	// take the name that they have in their file, if it is free.
	taken := map[string]bool{}
	order := slices.SortedFunc(maps.Keys(j.names), func(a, b target) int {
		if (a.file == main) != (b.file == main) {
			if a.file == main {
				return -1
			}
			return 1
		}
		return strings.Compare(a.file+a.at, b.file+b.at)
	})
	for _, t := range order {
		base := path.Base(t.at)
		name := base
		for i := 2; taken[t.kind()+"/"+name]; i++ {
			name = fmt.Sprintf("%s_%d", base, i)
		}
		taken[t.kind()+"/"+name] = true
		j.names[t] = name
	}

	out := map[string]any{}
	for k, v := range doc {
		if k != "definitions" && k != "parameters" && k != "responses" && k != "paths" {
			out[k] = v
		}
	}
	out["paths"] = j.rewrite(main, paths)
	for _, t := range order {
		v, err := j.find(t)
		if err != nil {
			return nil, err
		}
		of, _ := out[t.kind()].(map[string]any)
		if of == nil {
			of = map[string]any{}
			out[t.kind()] = of
		}
		one := j.rewrite(t.file, v)
		// The name of a definition can be the value of its discriminator.
		if s, _ := one.(map[string]any); s != nil && j.names[t] != path.Base(t.at) && s["allOf"] != nil && s["x-ms-discriminator-value"] == nil {
			s["x-ms-discriminator-value"] = path.Base(t.at)
		}
		of[strings.NewReplacer("~1", "/", "~0", "~").Replace(j.names[t])] = one
	}
	return out, nil
}

// madeFrom are the definitions of the same file with an allOf of t.
func (j *join) madeFrom(t target) ([]target, error) {
	if t.kind() != "definitions" {
		return nil, nil
	}
	doc, err := j.file(t.file)
	if err != nil {
		return nil, err
	}
	of, _ := doc["definitions"].(map[string]any)
	var out []target
	for _, name := range slices.Sorted(maps.Keys(of)) {
		s, _ := of[name].(map[string]any)
		parts, _ := s["allOf"].([]any)
		for _, p := range parts {
			part, _ := p.(map[string]any)
			if ref, ok := part["$ref"].(string); ok {
				if to, err := resolve(t.file, ref); err == nil && to == t {
					out = append(out, target{t.file, "/definitions/" + strings.NewReplacer("~", "~0", "/", "~1").Replace(name)})
				}
			}
		}
	}
	return out, nil
}

// choice says that something above t has a discriminator.
func (j *join) choice(t target) bool {
	for range 10 {
		v, err := j.find(t)
		s, _ := v.(map[string]any)
		if err != nil || s == nil {
			return false
		}
		if s["discriminator"] != nil {
			return true
		}
		parts, _ := s["allOf"].([]any)
		next := target{}
		for _, p := range parts {
			part, _ := p.(map[string]any)
			if ref, ok := part["$ref"].(string); ok {
				if next, err = resolve(t.file, ref); err != nil {
					return false
				}
			}
		}
		if next == (target{}) {
			return false
		}
		t = next
	}
	return false
}

// examples is where a $ref is to a file with an example, and not to a part of a
// specification.
const examples = "x-ms-examples"

func refer(file string, v any, need func(target)) error {
	switch v := v.(type) {
	case []any:
		for _, e := range v {
			if err := refer(file, e, need); err != nil {
				return err
			}
		}
	case map[string]any:
		if ref, ok := v["$ref"].(string); ok {
			t, err := resolve(file, ref)
			if err != nil {
				return err
			}
			need(t)
		}
		for _, k := range slices.Sorted(maps.Keys(v)) {
			if k != examples {
				if err := refer(file, v[k], need); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (j *join) rewrite(file string, v any) any {
	switch v := v.(type) {
	case []any:
		out := make([]any, len(v))
		for i, e := range v {
			out[i] = j.rewrite(file, e)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, e := range v {
			if ref, ok := e.(string); ok && k == "$ref" {
				t, _ := resolve(file, ref)
				out[k] = "#/" + t.kind() + "/" + j.names[t]
			} else if k != examples {
				out[k] = j.rewrite(file, e)
			}
		}
		return out
	}
	return v
}
