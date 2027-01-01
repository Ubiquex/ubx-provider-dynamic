package standin

import (
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"strings"
	"time"
)

// The spec of Kubernetes has no readOnly. What only the API server and the
// controllers set is in the reference of the API:
// https://kubernetes.io/docs/reference/kubernetes-api/common-definitions/object-meta/
//
// The resourceVersion isn't here. A change can have it, and a create can't.
var bySystem = []string{"uid", "creationTimestamp", "deletionTimestamp", "deletionGracePeriodSeconds", "generation", "managedFields", "selfLink"}

// byRequester is who asked for a certificate: "Populated by the API server on
// creation and immutable."
var byRequester = []string{"extra", "groups", "uid", "username"}

// annotateKubernetes writes readOnly where the reference says it. A status is
// written at /status, and the API server drops one that comes with the rest:
// https://github.com/kubernetes/community/blob/master/contributors/devel/sig-architecture/api-conventions.md#spec-and-status
func (s *Spec) annotateKubernetes() {
	schemas := asMap(asMap(s.doc["components"])["schemas"])
	for name, v := range schemas {
		props := asMap(asMap(v)["properties"])
		var only []string
		switch {
		case strings.HasSuffix(name, ".meta.v1.ObjectMeta"):
			only = bySystem
		case strings.HasSuffix(name, ".CertificateSigningRequestSpec"):
			only = byRequester
		case props["metadata"] != nil && props["status"] != nil:
			only = []string{"status"}
		}
		readOnly(props, only)
	}
}

// outdated is that a request names another resourceVersion than the thing has now. What
// is to be made has none.
func outdated(sent map[string]any, t *thing) string {
	v := text(asMap(sent["metadata"])["resourceVersion"])
	switch {
	case v == "" || t != nil && (t.version == nil || v == fmt.Sprint(*t.version)):
		return ""
	case t == nil:
		return "resourceVersion should not be set on objects to be created"
	}
	return fmt.Sprintf("Operation cannot be fulfilled: the object has been modified; please apply your changes to the latest version and try again. Its resourceVersion is %d, and the change has %s", *t.version, v)
}

// Applied is the annotation that "kubectl apply" writes: "the resource configuration
// (in JSON format) that was last applied". Everything here has it, as if somebody had used
// kubectl on it, and with Told in it. It is never to be seen in a state.
// https://kubernetes.io/docs/reference/labels-annotations-taints/#kubectl-kubernetes-io-last-applied-configuration
const (
	Applied = "kubectl.kubernetes.io/last-applied-configuration"
	Told    = "told-by-kubectl"
)

func (s *Standin) applies(sent map[string]any) map[string]any {
	out := maps.Clone(sent)
	meta := maps.Clone(asMap(out["metadata"]))
	if out == nil || meta == nil {
		return sent
	}
	all := maps.Clone(asMap(meta["annotations"]))
	if all == nil {
		all = map[string]any{}
	}
	all[Applied] = `{"data": {"password": "` + Told + `"}}`
	out["metadata"], meta["annotations"] = meta, all
	return out
}

// unapplied is why a change isn't taken: kubectl couldn't tell any more what it wrote.
func (s *Standin) unapplied(was, is map[string]any) string {
	had, has := asMap(asMap(was["metadata"])["annotations"])[Applied], asMap(asMap(is["metadata"])["annotations"])[Applied]
	if had == nil || reflect.DeepEqual(had, has) {
		return ""
	}
	return "metadata.annotations." + Applied + " is from kubectl, and the change takes it away"
}

// lives is what goes on with a thing in a cluster with nobody doing anything. Every
// answer has another resourceVersion, other times in managedFields and another
// status than the one before.
func (s *Standin) lives(out map[string]any, t *thing) {
	meta := asMap(out["metadata"])
	if t.version == nil || meta == nil {
		return
	}
	s.clock++
	*t.version = 1000 + s.clock
	meta["resourceVersion"], meta["generation"] = fmt.Sprint(*t.version), json.Number(fmt.Sprint(t.writes+1))
	s.passes(meta["managedFields"])
	s.passes(out["status"])
}

// passes gives every number and every time in a value the one of now.
func (s *Standin) passes(v any) any {
	switch v := v.(type) {
	case map[string]any:
		for name, in := range v {
			v[name] = s.passes(in)
		}
	case []any:
		for i, in := range v {
			v[i] = s.passes(in)
		}
	case json.Number, int, int64, float64:
		return json.Number(fmt.Sprint(s.clock))
	case string:
		if _, err := time.Parse(time.RFC3339, v); err == nil {
			return time.Date(2026, 1, 1, 0, 0, s.clock, 0, time.UTC).Format(time.RFC3339)
		}
	}
	return v
}
