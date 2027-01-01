package dynserver

import (
	"context"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
)

// Somebody made a Secret with "kubectl apply", which has its data once more in an
// annotation. ubx adopts it, changes its annotations and takes them all out.
func TestWhatKubectlAppliedIsNotOurs(t *testing.T) {
	const told = `"kubectl.kubernetes.io/last-applied-configuration": "{\"data\": \"hush\"}"`
	x := pod(t)
	x.answers(200, `{"metadata": {"name": "a", "annotations": {`+told+`}}, "spec": {"size": 1}}`)
	was := x.read(object{"metadata": object{"name": "a"}})
	if all := was["metadata"].(object)["annotations"]; all != nil {
		t.Errorf("there are annotations: %v", all)
	}

	// The first one of ours goes beside it.
	x.answers(200, `{"metadata": {"name": "a", "annotations": {"ours": "1", `+told+`}}, "spec": {"size": 1}}`)
	was = x.must(was, object{"metadata": object{"name": "a", "annotations": object{"ours": "1"}}, "spec": object{"size": 1}})
	x.was(request{"PATCH", "/api/v1/pods/a", `{"metadata": {"annotations": {"ours": "1"}}}`})
	equal(t, "the annotations", was["metadata"].(object)["annotations"], object{"ours": "1"})
	equal(t, "the annotations of a read", x.read(was)["metadata"].(object)["annotations"], object{"ours": "1"})

	// Without any of ours there are none, and that one stays.
	x.answers(200, `{"metadata": {"name": "a", "annotations": {`+told+`}}, "spec": {"size": 1}}`)
	now := x.must(was, object{"metadata": object{"name": "a"}, "spec": object{"size": 1}})
	x.was(request{"PATCH", "/api/v1/pods/a", `{"metadata": {"annotations": {"ours": null}}}`})
	if all := now["metadata"].(object)["annotations"]; all != nil {
		t.Errorf("there are annotations left: %v", all)
	}
}

func TestNobodyWritesWhatKubectlApplied(t *testing.T) {
	x := pod(t)
	x.answers(200, `{}`)
	wants := object{"metadata": object{"name": "a", "annotations": object{applied: "{}"}}}
	refused := map[string]string{}
	_, refused["a create"] = x.apply(nil, wants)
	_, refused["a change"] = x.apply(object{"metadata": object{"name": "a"}}, wants)
	checked, err := x.s.ValidateResourceConfig(context.Background(), &tfprotov6.ValidateResourceConfigRequest{TypeName: x.rt.TypeName, Config: x.value(wants)})
	if err != nil {
		t.Fatal(err)
	}
	plan, err := x.s.PlanResourceChange(context.Background(), &tfprotov6.PlanResourceChangeRequest{TypeName: x.rt.TypeName, PriorState: x.value(nil), ProposedNewState: x.value(wants)})
	if err != nil {
		t.Fatal(err)
	}
	for what, d := range map[string][]*tfprotov6.Diagnostic{"a config": checked.Diagnostics, "a plan": plan.Diagnostics} {
		for _, one := range d {
			refused[what] += one.Detail
		}
	}
	for _, what := range []string{"a config", "a plan", "a create", "a change"} {
		if !strings.Contains(refused[what], applied+" can't be set") {
			t.Errorf("%s with the annotation says %q", what, refused[what])
		}
	}
	x.was()
}
