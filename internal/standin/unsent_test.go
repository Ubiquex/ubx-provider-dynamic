package standin

import "testing"

const group = `{
 "info": {"version": "1"}, "servers": [{"url": "https://api.example.com"}],
 "paths": {"/groups/{name}": {
   "parameters": [{"name": "name", "in": "path", "required": true, "schema": {"type": "string"}}],
   "put": {"requestBody": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/asked"}}}},
    "responses": {"200": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/shown"}}}}}},
   "get": {"responses": {"200": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/shown"}}}}}},
   "delete": {"responses": {"204": {}}}}},
 "components": {"schemas": {
  "asked": {"type": "object", "required": ["title"], "properties": {
    "title": {"type": "string"},
    "limits": {"type": "object", "properties": {"size": {"type": "integer"}}},
    "members": {"type": "array", "items": {"type": "object", "required": ["value", "label"], "properties": {"value": {"type": "string"}, "label": {"type": "string"}}}}}},
  "shown": {"type": "object", "properties": {
    "title": {"type": "string"},
    "limits": {"type": "object", "properties": {"size": {"type": "integer"}}},
    "members": {"type": "array", "items": {"type": "object", "properties": {"value": {"type": "string"}}}}}}
 }}}`

// An answer can have more than was sent, but not a member that nobody could
// have made: a request can't be without the label. One that was sent is there,
// without the label, which no answer has.
func TestWhatNobodySent(t *testing.T) {
	spec, err := Read([]byte(group))
	if err != nil {
		t.Fatal(err)
	}
	asked(t, New(spec), []ask{
		{"a group without members", "PUT", `{"title":"x"}`, 200, `{"limits":{"size":1},"title":"x"}`},
		{"a member without a label", "PUT", `{"title":"x","members":[{"value":"v"}]}`, 422, ""},
		{"a group with one", "PUT", `{"title":"x","members":[{"value":"v","label":"l"}]}`, 200, `{"limits":{"size":1},"members":[{"value":"v"}],"title":"x"}`},
	})
}
