package standin

import (
	_ "embed"
	"regexp"
	"strings"
)

//go:embed server.txt
var server string

// saysServer are the words of a description for what only the server sets, where they
// are a sentence or stand in brackets.
var saysServer = regexp.MustCompile(`(?i)(^|[.;)\]@]\s*|\()(\[?(output ?only|read[- ]only|response only|auto-generated)( field)?([.)\]]|$)|this (is an?|field is|property is) (read|output)[- ]only( field| property)?([.]|$))`)

// annotateServer writes readOnly where server.txt or a description says it.
func annotateServer(schemas map[string]any) {
	for line := range strings.Lines(server) {
		if w := strings.Fields(line); len(w) > 1 && w[0] != "#" {
			for _, path := range w[1:] {
				props, in := asMap(asMap(schemas[w[0]])["properties"]), strings.Split(path, ".")
				for _, name := range in[:len(in)-1] {
					props = asMap(asMap(props[name])["properties"])
				}
				readOnly(props, in[len(in)-1:])
			}
		}
	}
	for _, v := range schemas {
		props := asMap(asMap(v)["properties"])
		for name, p := range props {
			if saysServer.MatchString(text(asMap(p)["description"])) {
				readOnly(props, []string{name})
			}
		}
	}
}

// byServer are the paths that server.txt has for a type of AWS.
func byServer(typeName string) []string {
	for line := range strings.Lines(server) {
		if w := strings.Fields(line); len(w) > 1 && w[0] == typeName {
			return w[1:]
		}
	}
	return nil
}

// readOnly marks these of the properties. What is beside a $ref doesn't count, so
// that becomes a part.
func readOnly(props map[string]any, only []string) {
	for _, name := range only {
		p := asMap(props[name])
		if p == nil {
			continue
		}
		if ref := text(p["$ref"]); ref != "" {
			delete(p, "$ref")
			p["allOf"] = []any{map[string]any{"$ref": ref}}
		}
		p["readOnly"] = true
	}
}
