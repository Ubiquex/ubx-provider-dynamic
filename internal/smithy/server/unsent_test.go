package server

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/ubiquex/ubx-provider-dynamic/internal/restexec"
	"github.com/ubiquex/ubx-provider-dynamic/internal/smithy"
	"github.com/ubiquex/ubx-provider-dynamic/internal/smithy/wireexec"
	"github.com/ubiquex/ubx-provider-dynamic/internal/unsent"
)

// No published provider has a resource from a Smithy model, so the circle doesn't
// come here.
func TestNothingWasSent(t *testing.T) {
	m := loadFixture(t, "../testdata/sqs.json")
	built, _, err := smithy.Build(m, "aws", smithy.DefaultKnownNames())
	if err != nil {
		t.Fatal(err)
	}
	svc, err := smithy.FindService(m)
	if err != nil {
		t.Fatal(err)
	}
	const name = "aws_sqs_queue"
	queue := built[name]
	fixed := *queue
	fixed.UpdateOperationID, fixed.DeleteOperationID = "", ""
	built["aws_sqs_fixed"] = &fixed

	value := func(v tftypes.Value) *tfprotov6.DynamicValue {
		dv, err := tfprotov6.NewDynamicValue(queue.ObjectType, v)
		if err != nil {
			t.Fatal(err)
		}
		return &dv
	}
	none := value(tftypes.NewValue(queue.ObjectType, nil))
	one := value(objectValue(queue.ObjectType, map[string]string{"queue_url": "https://sqs.example.com/1/one", "queue_name": "one"}))
	bad := &tfprotov6.DynamicValue{JSON: []byte(`{"nothing_like_this": 1}`)}

	for _, c := range []struct {
		does, typ      string
		prior, planned *tfprotov6.DynamicValue
		private        string
		code           int
		fails, marked  bool
	}{
		{"a create", name, none, one, "", 200, false, false},
		{"a create that the API refuses", name, none, one, "", 400, true, false},
		{"a create of something else", name, none, bad, "", 200, true, true},
		{"a change", name, one, one, "", 200, false, false},
		{"a change that the API refuses", name, one, one, "", 400, true, false},
		{"a change of what has none", "aws_sqs_fixed", one, one, "", 200, true, true},
		{"a delete", name, one, none, "planned", 200, false, false},
		{"a delete that the API refuses", name, one, none, "planned", 400, true, false},
		{"a delete without a plan", name, one, none, "", 200, true, true},
		{"a delete of what has none", "aws_sqs_fixed", one, none, "planned", 200, true, true},
		{"a delete of something else", name, bad, none, "planned", 200, true, true},
		{"a type that isn't there", "aws_sqs_nothing", none, one, "", 200, true, true},
	} {
		asked := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			asked++
			w.Header().Set("Content-Type", "application/x-amz-json-1.0")
			w.WriteHeader(c.code)
			w.Write([]byte(`{}`))
		}))
		s := &Server{ProviderName: "aws", Resources: built, Model: m, Wire: &wireexec.Client{Rest: restexec.NewClient(srv.URL, nil), Model: m, Service: svc, TargetPrefix: "AmazonSQS"}}
		res, err := s.ApplyResourceChange(t.Context(), &tfprotov6.ApplyResourceChangeRequest{TypeName: c.typ, PriorState: c.prior, PlannedState: c.planned, PlannedPrivate: []byte(c.private)})
		srv.Close()
		if err != nil {
			t.Errorf("%s: %v", c.does, err)
			continue
		}
		if fails := len(res.Diagnostics) > 0; fails != c.fails {
			t.Errorf("%s: %+v", c.does, res.Diagnostics)
		}
		if marked := string(res.Private) == unsent.Mark; marked != c.marked || marked != (asked == 0) || !marked && len(res.Private) > 0 {
			t.Errorf("%s: Private is %q after %d requests", c.does, res.Private, asked)
		}
	}
}
