package discoverydoc

import (
	"testing"
	"time"
)

// buildPubSubShapedDoc mirrors the real structural shape confirmed live
// against Google Cloud Pub/Sub's own real, published discovery document
// (https://pubsub.googleapis.com/$discovery/rest?version=v1) before this
// package was written: a "topics" resource nested under "projects", real
// get/create/patch/delete methods, a request/response schema shared by
// name, and a real readOnly output field.
func buildPubSubShapedDoc() *Document {
	return &Document{
		Name: "pubsub",
		Schemas: map[string]*rawSchema{
			"Topic": {
				Type: "object",
				Properties: map[string]*rawSchema{
					"name":                     {Type: "string", Description: "The name of the topic."},
					"messageRetentionDuration": {Type: "string", Description: "How long to retain messages."},
					"state":                    {Type: "string", ReadOnly: true, Enum: []string{"STATE_UNSPECIFIED", "ACTIVE"}},
				},
			},
		},
		Resources: map[string]*rawResource{
			"projects": {
				Resources: map[string]*rawResource{
					"topics": {
						Methods: map[string]*rawMethod{
							"create": {HTTPMethod: "PUT", FlatPath: "v1/projects/{projectsId}/topics/{topicsId}", Request: &rawRef{Ref: "Topic"}, Response: &rawRef{Ref: "Topic"}},
							"get":    {HTTPMethod: "GET", FlatPath: "v1/projects/{projectsId}/topics/{topicsId}", Response: &rawRef{Ref: "Topic"}},
							"patch":  {HTTPMethod: "PATCH", FlatPath: "v1/projects/{projectsId}/topics/{topicsId}", Request: &rawRef{Ref: "Topic"}, Response: &rawRef{Ref: "Topic"}},
							"delete": {HTTPMethod: "DELETE", FlatPath: "v1/projects/{projectsId}/topics/{topicsId}"},
							"list":   {HTTPMethod: "GET", FlatPath: "v1/projects/{projectsId}/topics"},
						},
					},
				},
			},
		},
	}
}

func TestConvertSchema_SelfReferential_DoesNotHang(t *testing.T) {
	all := map[string]*rawSchema{
		"Node": {Type: "object", Properties: map[string]*rawSchema{
			"child": {Ref: "Node"},
		}},
	}
	done := make(chan struct{}, 1)
	go func() {
		convertSchema(&rawSchema{Ref: "Node"}, all, map[string]bool{})
		done <- struct{}{}
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("convertSchema hung on a self-referential $ref")
	}
}

func TestConvertSchema_ArrayOfObjects(t *testing.T) {
	all := map[string]*rawSchema{
		"Item": {Type: "object", Properties: map[string]*rawSchema{
			"id": {Type: "string"},
		}},
	}
	raw := &rawSchema{Type: "array", Items: &rawSchema{Ref: "Item"}}
	s := convertSchema(raw, all, map[string]bool{})
	if s.Type == nil || !s.Type.Is("array") {
		t.Fatalf("expected an array type, got %+v", s.Type)
	}
	if s.Items == nil || s.Items.Value == nil || s.Items.Value.Properties["id"] == nil {
		t.Fatalf("expected a resolved 'Item' object with an 'id' property in Items, got %+v", s.Items)
	}
}

// TestSingularize_RealEsPlurals is the real, found-in-review fix,
// TWICE over. Round 1: the original `strings.TrimSuffix(s, "s")`
// mishandled every real "-es" English plural, confirmed live against
// the real, current compute/v1 Discovery Document --
// "addresses"/"policies"/"proxies" all produced a genuinely misspelled
// singular ("addresse", "policie", "proxie"), 22 real resources
// affected. Round 2: that first fix over-corrected -- checking the
// suffix BEFORE stripping "es" wrongly matched real words that
// already end in "-se" in their own singular form, shipped and
// caught only by re-reading the real generated page list before
// reporting done: "licenses" -> "licens" (real, live, briefly
// shipped). "license"/"house"/"purse" are this test's own real
// regression guards for that second bug specifically -- never delete
// them as "redundant" with the -es cases above them.
func TestSingularize_RealEsPlurals(t *testing.T) {
	cases := map[string]string{
		"addresses":      "address",
		"policies":       "policy",
		"proxies":        "proxy",
		"instances":      "instance",
		"backendBuckets": "backendBucket",
		"boxes":          "box",
		"branches":       "branch",
		"dishes":         "dish",
		"licenses":       "license",
		"houses":         "house",
		"purses":         "purse",
		"dns":            "dn", // real, known limitation: a genuine non-plural ending in "s" -- see doc comment
	}
	for in, want := range cases {
		if got := singularize(in); got != want {
			t.Errorf("singularize(%q) = %q, want %q", in, got, want)
		}
	}
}
