package openapi

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// The files of a service refer to each other, and only a part of one is used.
func TestLoadPart(t *testing.T) {
	files := map[string]string{
		"https://example.com/a/disk.json": `{"swagger": "2.0", "info": {"title": "t", "version": "2025-01-01"}, "host": "management.azure.com", "paths": {
		  "/disks/{name}": {"parameters": [{"$ref": "../common/types.json#/parameters/Name"}],
		   "get": {"x-ms-examples": {"one": {"$ref": "./examples/none.json"}}, "responses": {"200": {"description": "ok", "schema": {"$ref": "#/definitions/Disk"}}, "default": {"description": "no", "schema": {"$ref": "../common/types.json#/definitions/Error"}}}}},
		  "/old/{name}": {"get": {"parameters": [{"name": "name", "in": "path", "required": true, "type": "string"}], "responses": {"200": {"description": "ok", "schema": {"$ref": "#/definitions/Old"}}}}}},
		 "definitions": {
		  "Disk": {"type": "object", "properties": {"sku": {"$ref": "../common/types.json#/definitions/Sku"}, "own": {"$ref": "#/definitions/Sku"}, "source": {"$ref": "#/definitions/Source"}}},
		  "Sku": {"type": "object", "properties": {"mine": {"type": "string"}}},
		  "Source": {"type": "object", "discriminator": "kind", "required": ["kind"], "properties": {"kind": {"type": "string"}}},
		  "Copy": {"allOf": [{"$ref": "#/definitions/Source"}], "properties": {"from": {"type": "string"}}},
		  "Old": {"type": "object"}}}`,
		"https://example.com/common/types.json": `{"swagger": "2.0", "info": {"title": "t", "version": "1"}, "paths": {}, "parameters": {"Name": {"name": "name", "in": "path", "required": true, "type": "string"}, "Unused": {"name": "x", "in": "query", "type": "string"}},
		 "definitions": {"Sku": {"type": "object", "properties": {"theirs": {"type": "string"}, "next": {"$ref": "#/definitions/Sku"}}}, "Error": {"type": "object"}, "Unused": {"type": "object"}}}`,
	}
	read := func(url string) ([]byte, error) {
		if files[url] == "" {
			return nil, fmt.Errorf("nobody has %s", url)
		}
		return []byte(files[url]), nil
	}
	raw, doc, err := LoadPart("https://example.com/a/disk.json", read, func(p string) bool { return strings.HasPrefix(p, "/disks") })
	if err != nil {
		t.Fatal(err)
	}
	if doc.Paths.Len() != 1 || doc.Paths.Value("/disks/{name}") == nil {
		t.Errorf("the paths are %v", doc.Paths.Map())
	}
	var names []string
	for name := range doc.Components.Schemas {
		names = append(names, name)
	}
	// Nothing refers to Copy, which is one of the kinds of a Source. Nothing that
	// is used needs Old and Unused.
	if slices.Sort(names); !slices.Equal(names, []string{"Copy", "Disk", "Error", "Sku", "Sku_2", "Source"}) {
		t.Errorf("the schemas are %v", names)
	}
	disk := doc.Components.Schemas["Disk"].Value.Properties
	if disk["own"].Value.Properties["mine"] == nil || disk["sku"].Value.Properties["theirs"] == nil {
		t.Error("two definitions with one name are mixed up")
	}
	if strings.Contains(string(raw), "none.json") || strings.Contains(string(raw), "example.com") {
		t.Error("the document refers to another file, or to an example")
	}
	if again, _, err := LoadPart("https://example.com/a/disk.json", read, func(p string) bool { return strings.HasPrefix(p, "/disks") }); err != nil || string(again) != string(raw) {
		t.Errorf("a second run gives another document (%v)", err)
	}

	files["https://example.com/a/disk.json"] = strings.Replace(files["https://example.com/a/disk.json"], "definitions/Error", "definitions/Lost", 1)
	if _, _, err := LoadPart("https://example.com/a/disk.json", read, func(string) bool { return true }); err == nil || !strings.Contains(err.Error(), "/definitions/Lost") {
		t.Errorf("a reference to nothing gives %v", err)
	}
}
