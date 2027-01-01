package snapshot

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/ubiquex/ubx-provider-dynamic/internal/config"
)

// ---------------------------------------------------------------------
// cloudformation
// ---------------------------------------------------------------------

// widgetCFNSchemaV1/V2AddsField are real, minimal, self-contained CFN
// resource schema JSON documents (the real "typeName"/"properties"/
// "required"/"readOnlyProperties"/"primaryIdentifier" wire shape
// internal/cloudformation.ResourceSchema's own JSON tags expect) -- V2
// adds a purely additive field on top of V1, matching the same real
// minor-bump shape internal/snapshot's own openapi tests already prove.
const widgetCFNSchemaV1 = `{
  "typeName": "AWS::Widget::Thing", "handlers": {"create": {}, "read": {}, "update": {}, "delete": {}, "list": {}},
  "properties": {
    "id": {"type": "string"},
    "name": {"type": "string"}
  },
  "required": ["name"],
  "readOnlyProperties": ["/properties/id"],
  "primaryIdentifier": ["/properties/id"]
}`

const widgetCFNSchemaV2AddsField = `{
  "typeName": "AWS::Widget::Thing", "handlers": {"create": {}, "read": {}, "update": {}, "delete": {}, "list": {}},
  "properties": {
    "id": {"type": "string"},
    "name": {"type": "string"},
    "color": {"type": "string"}
  },
  "required": ["name"],
  "readOnlyProperties": ["/properties/id"],
  "primaryIdentifier": ["/properties/id"]
}`

// serveCFNZip builds a real, in-memory zip (the exact real shape
// internal/cloudformation.Fetch/parseRegistryZip already parses -- one
// "aws-*.json" entry per resource type) and serves it over httptest,
// mirroring the real, live CloudformationSchema.zip registry shape.
func serveCFNZip(t *testing.T, entries map[string]string) string {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip.Create(%s): %v", name, err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatalf("zip write %s: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip.Close: %v", err)
	}
	zipBytes := buf.Bytes()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/zip")
		w.Write(zipBytes)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestGenerateCloudFormationMember_FirstEverMember_RealMinorLevel(t *testing.T) {
	url := serveCFNZip(t, map[string]string{"aws-widget-thing.json": widgetCFNSchemaV1})
	member, _, level, err := GenerateCloudFormationMember("aws", url, config.Provider{BaseURL: "https://cloudcontrolapi.us-east-1.amazonaws.com"}, nil)
	if err != nil {
		t.Fatalf("GenerateCloudFormationMember: %v", err)
	}
	if level != Minor {
		t.Errorf("first-ever member level = %s, want minor", level)
	}
	if member.SchemaSource != SchemaSourceCloudFormation {
		t.Errorf("SchemaSource = %q, want %q", member.SchemaSource, SchemaSourceCloudFormation)
	}
	var probe map[string]any
	if err := json.Unmarshal(member.RawSpec, &probe); err != nil {
		t.Fatalf("RawSpec is not valid JSON: %v", err)
	}

	built, err := LoadCloudFormationMember("aws", member)
	if err != nil {
		t.Fatalf("LoadCloudFormationMember: %v", err)
	}
	if len(built) != 1 {
		t.Fatalf("LoadCloudFormationMember reconstructed %d resources, want 1", len(built))
	}
}

func TestGenerateCloudFormationMember_AdditiveChange_RealMinorLevel(t *testing.T) {
	execCfg := config.Provider{BaseURL: "https://cloudcontrolapi.us-east-1.amazonaws.com"}
	prevMember, _, _, err := GenerateCloudFormationMember("aws", serveCFNZip(t, map[string]string{"aws-widget-thing.json": widgetCFNSchemaV1}), execCfg, nil)
	if err != nil {
		t.Fatalf("first generation: %v", err)
	}

	_, _, level, err := GenerateCloudFormationMember("aws", serveCFNZip(t, map[string]string{"aws-widget-thing.json": widgetCFNSchemaV2AddsField}), execCfg, prevMember)
	if err != nil {
		t.Fatalf("second generation: %v", err)
	}
	if level != Minor {
		t.Errorf("real additive change level = %s, want minor", level)
	}
}

// ---------------------------------------------------------------------
// smithy
// ---------------------------------------------------------------------

// realSQSSmithyModel is a real, previously-fetched SQS Smithy model
// (internal/smithy/testdata/sqs.json, fetched live from aws/api-models-aws
// -- the same real fixture internal/smithy's own tests already use), not
// a synthetic model invented to fit this test.
func realSQSSmithyModel(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile("../smithy/testdata/sqs.json")
	if err != nil {
		t.Fatalf("read real SQS Smithy fixture: %v", err)
	}
	return data
}

func serveBytes(t *testing.T, body []byte) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write(body)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestGenerateSmithyMember_RealSQSFixture_FirstEverMember(t *testing.T) {
	url := serveBytes(t, realSQSSmithyModel(t))
	member, _, level, err := GenerateSmithyMember("aws", "aws", url, "AmazonSQS", config.Provider{BaseURL: "https://sqs.us-east-1.amazonaws.com"}, nil)
	if err != nil {
		t.Fatalf("GenerateSmithyMember: %v", err)
	}
	if level != Minor {
		t.Errorf("first-ever member level = %s, want minor", level)
	}
	if member.SchemaSource != SchemaSourceSmithy {
		t.Errorf("SchemaSource = %q, want %q", member.SchemaSource, SchemaSourceSmithy)
	}
	if member.WireName != "aws" {
		t.Errorf("WireName = %q, want %q (not stored on generate, or lost)", member.WireName, "aws")
	}
	if member.TargetPrefix != "AmazonSQS" {
		t.Errorf("TargetPrefix = %q, want %q", member.TargetPrefix, "AmazonSQS")
	}

	resources, err := LoadSmithyMember("aws", member)
	if err != nil {
		t.Fatalf("LoadSmithyMember: %v", err)
	}
	if len(resources) == 0 {
		t.Fatal("LoadSmithyMember reconstructed zero resources from a real, resource-shaped SQS model")
	}
}

func TestGenerateSmithyMember_WireNameFallsBackToMemberName_WhenEmpty(t *testing.T) {
	url := serveBytes(t, realSQSSmithyModel(t))
	member, _, _, err := GenerateSmithyMember("aws", "aws", url, "AmazonSQS", config.Provider{BaseURL: "https://sqs.us-east-1.amazonaws.com"}, nil)
	if err != nil {
		t.Fatalf("GenerateSmithyMember: %v", err)
	}
	member.WireName = "" // simulate a real member with no explicit override

	resources, err := LoadSmithyMember("aws", member)
	if err != nil {
		t.Fatalf("LoadSmithyMember with empty WireName: %v", err)
	}
	if len(resources) == 0 {
		t.Fatal("LoadSmithyMember with empty WireName (fallback to member name) reconstructed zero resources")
	}
}

// ---------------------------------------------------------------------
// discovery_docs
// ---------------------------------------------------------------------

// widgetDiscoveryDocV1/V2AddsField mirror the real structural shape
// internal/discoverydoc's own tests already confirm live against Google
// Cloud Pub/Sub (buildPubSubShapedDoc) -- the real "schemas"/"resources"/
// "methods" wire vocabulary internal/discoverydoc.Document's own JSON
// tags expect, not an invented shape. widgetSummaries can only be read, and so
// it is no type.
const widgetDiscoveryDocV1 = `{
  "name": "widget",
  "schemas": {
    "Widget": {
      "type": "object",
      "properties": {
        "name": {"type": "string", "description": "The widget's own name."},
        "id": {"type": "string", "readOnly": true}
      }
    }
  },
  "resources": {
    "widgets": {
      "methods": {
        "get":    {"httpMethod": "GET",  "flatPath": "v1/widgets/{widgetsId}", "response": {"$ref": "Widget"}},
        "create": {"httpMethod": "POST", "flatPath": "v1/widgets",             "request": {"$ref": "Widget"}, "response": {"$ref": "Widget"}},
        "delete": {"httpMethod": "DELETE", "flatPath": "v1/widgets/{widgetsId}"}
      }
    },
    "widgetSummaries": {
      "methods": {
        "get": {"httpMethod": "GET", "flatPath": "v1/widgetSummaries", "response": {"$ref": "Widget"}}
      }
    }
  }
}`

const widgetDiscoveryDocV2AddsField = `{
  "name": "widget",
  "schemas": {
    "Widget": {
      "type": "object",
      "properties": {
        "name": {"type": "string", "description": "The widget's own name."},
        "id": {"type": "string", "readOnly": true},
        "color": {"type": "string"}
      }
    }
  },
  "resources": {
    "widgets": {
      "methods": {
        "get":    {"httpMethod": "GET",  "flatPath": "v1/widgets/{widgetsId}", "response": {"$ref": "Widget"}},
        "create": {"httpMethod": "POST", "flatPath": "v1/widgets",             "request": {"$ref": "Widget"}, "response": {"$ref": "Widget"}},
        "delete": {"httpMethod": "DELETE", "flatPath": "v1/widgets/{widgetsId}"}
      }
    },
    "widgetSummaries": {
      "methods": {
        "get": {"httpMethod": "GET", "flatPath": "v1/widgetSummaries", "response": {"$ref": "Widget"}}
      }
    }
  }
}`

func TestGenerateDiscoveryDocMember_FirstEverMember_RealMinorLevel(t *testing.T) {
	url := serveSpec(t, widgetDiscoveryDocV1)
	member, _, level, err := GenerateDiscoveryDocMember("widget", "widget", url, config.Provider{BaseURL: "https://widget.googleapis.com"}, nil)
	if err != nil {
		t.Fatalf("GenerateDiscoveryDocMember: %v", err)
	}
	if level != Minor {
		t.Errorf("first-ever member level = %s, want minor", level)
	}
	if member.SchemaSource != SchemaSourceDiscoveryDoc {
		t.Errorf("SchemaSource = %q, want %q", member.SchemaSource, SchemaSourceDiscoveryDoc)
	}

	built, err := LoadOpenAPIMember("widget", member)
	if err != nil {
		t.Fatalf("LoadOpenAPIMember: %v", err)
	}
	if len(built) == 0 {
		t.Fatal("LoadOpenAPIMember reconstructed zero resources from a real, CRUD-shaped document")
	}
}

func TestGenerateDiscoveryDocMember_AdditiveChange_RealMinorLevel(t *testing.T) {
	execCfg := config.Provider{BaseURL: "https://widget.googleapis.com"}
	prevMember, _, _, err := GenerateDiscoveryDocMember("widget", "widget", serveSpec(t, widgetDiscoveryDocV1), execCfg, nil)
	if err != nil {
		t.Fatalf("first generation: %v", err)
	}

	_, _, level, err := GenerateDiscoveryDocMember("widget", "widget", serveSpec(t, widgetDiscoveryDocV2AddsField), execCfg, prevMember)
	if err != nil {
		t.Fatalf("second generation: %v", err)
	}
	if level != Minor {
		t.Errorf("real additive change level = %s, want minor", level)
	}
}
