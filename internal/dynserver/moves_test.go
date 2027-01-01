package dynserver

import (
	"strings"
	"testing"
)

// pod is a type of Kubernetes with what its spec says, which is nothing of who sets
// what but in the words of a description.
func pod(t *testing.T) *api {
	return newAPIOf(t, "kubernetes", `{"openapi": "3.0.0", "info": {"title": "t", "version": "1"}, "servers": [{"url": "https://example.com"}], "paths": {
	 "/api/v1/pods": {"post": {"x-kubernetes-action": "post", "requestBody": {"content": {"*/*": {"schema": {"$ref": "#/components/schemas/Pod"}}}},
	   "responses": {"201": {"description": "", "content": {"application/json": {"schema": {"$ref": "#/components/schemas/Pod"}}}}}}},
	 "/api/v1/pods/{name}": {"parameters": [{"name": "name", "in": "path", "required": true, "schema": {"type": "string"}}],
	   "get": {"x-kubernetes-action": "get", "responses": {"200": {"description": "", "content": {"application/json": {"schema": {"$ref": "#/components/schemas/Pod"}}}}}},
	   "patch": {"x-kubernetes-action": "patch", "requestBody": {"content": {"*/*": {"schema": {"type": "object"}}}}, "responses": {"200": {"description": "", "content": {"application/json": {"schema": {"$ref": "#/components/schemas/Pod"}}}}}},
	   "delete": {"x-kubernetes-action": "delete", "responses": {"200": {"description": ""}}}}},
	 "components": {"schemas": {
	  "Time": {"type": "string", "format": "date-time", "description": "Time is a wrapper around time.Time."},
	  "Meta": {"type": "object", "properties": {"name": {"type": "string", "description": "Cannot be updated."}, "labels": {"type": "object", "additionalProperties": {"type": "string"}}, "annotations": {"type": "object", "additionalProperties": {"type": "string"}},
	   "uid": {"type": "string", "description": "Populated by the system. Read-only."}, "creationTimestamp": {"$ref": "#/components/schemas/Time"},
	   "resourceVersion": {"type": "string", "description": "Populated by the system. Read-only."}, "generation": {"type": "integer", "description": "Populated by the system. Read-only."},
	   "managedFields": {"type": "array", "items": {"type": "object", "properties": {"manager": {"type": "string"}, "time": {"$ref": "#/components/schemas/Time"}}}}}},
	  "Pod": {"type": "object", "properties": {"metadata": {"$ref": "#/components/schemas/Meta"}, "spec": {"type": "object", "properties": {"size": {"type": "integer"}}},
	   "status": {"type": "object", "properties": {"phase": {"type": "string"}, "ip": {"type": "string"}, "last": {"type": "object", "properties": {"at": {"type": "string"}, "by": {"type": "string"}}},
	    "conditions": {"type": "array", "items": {"type": "object", "required": ["type"], "properties": {"type": {"type": "string"}}}}}}}}}}}`)
}

// The server gives these another value without anybody having changed anything. A read
// has what the state has, and what it has no value for as it is now.
func TestWhatMovesByItselfIsNoDrift(t *testing.T) {
	x := pod(t)
	x.answers(201, `{"metadata": {"name": "a", "uid": "u1", "creationTimestamp": "2026-01-01T00:00:00Z", "resourceVersion": "7", "generation": 1, "managedFields": [{"manager": "ubx", "time": "2026-01-01T00:00:00Z"}]},
	 "spec": {"size": 1}, "status": {"phase": "Pending", "last": {"at": "one"}, "conditions": [{"type": "New"}]}}`)
	was := x.must(nil, object{"metadata": object{"name": "a"}, "spec": object{"size": 1}})
	x.was(request{"POST", "/api/v1/pods", `{"metadata": {"name": "a"}, "spec": {"size": 1}}`})

	x.answers(200, `{"metadata": {"name": "a", "uid": "u1", "creationTimestamp": "2026-01-01T00:00:00Z", "resourceVersion": "99", "generation": 2, "managedFields": [{"manager": "ubx", "time": "2026-01-02T00:00:00Z"}, {"manager": "kubelet"}]},
	 "spec": {"size": 1}, "status": {"phase": "Running", "ip": "10.0.0.1", "last": {"at": "two", "by": "kubelet"}, "conditions": []}}`)
	now := x.read(was)
	equal(t, "the metadata", now["metadata"], was["metadata"])
	equal(t, "the status", now["status"], object{"phase": "Pending", "ip": "10.0.0.1", "last": object{"at": "one", "by": "kubelet"}, "conditions": []any{object{"type": "New"}}})

	// What a person can set is drift, and so is another thing under the same name.
	x.answers(200, `{"metadata": {"name": "a", "uid": "u2", "creationTimestamp": "2026-02-02T00:00:00Z", "labels": {"x": "y"}}, "spec": {"size": 3}}`)
	now = x.read(was)
	meta := now["metadata"].(object)
	equal(t, "what a person can set", []any{now["spec"], meta["labels"], meta["uid"], meta["creation_timestamp"], meta["resource_version"]}, []any{object{"size": 3}, object{"x": "y"}, "u2", "2026-02-02T00:00:00Z", "7"})

	// A state that knows nothing of it gets the one of now.
	if v := x.read(object{"metadata": object{"name": "a"}})["metadata"].(object)["uid"]; v != "u2" {
		t.Errorf("the uid is %v", v)
	}
}

// The undo of a change has the whole state of before in its plan. None of what only
// the server sets is sent, and the answer has the new values.
func TestAnUndoSendsNoResourceVersion(t *testing.T) {
	x := pod(t)
	was := object{"metadata": object{"name": "a", "uid": "u1", "resource_version": "99", "generation": 2}, "spec": object{"size": 3}, "status": object{"phase": "Running"}}
	old := object{"metadata": object{"name": "a", "uid": "u1", "resource_version": "7", "generation": 1}, "spec": object{"size": 1}, "status": object{"phase": "Pending"}}
	x.answers(200, `{"metadata": {"name": "a", "uid": "u1", "resourceVersion": "100", "generation": 3}, "spec": {"size": 1}, "status": {"phase": "Running"}}`)
	got := x.must(was, old)
	x.was(request{"PATCH", "/api/v1/pods/a", `{"spec": {"size": 1}}`})
	if v := got["metadata"].(object)["resource_version"]; v != "100" {
		t.Errorf("the state has the resourceVersion %v", v)
	}
}

func TestNobodyCanSetWhatTheServerSets(t *testing.T) {
	x := pod(t)
	for _, a := range x.rt.Schema.Block.Attributes {
		if a.Name == "status" && (a.Optional || a.Required) {
			t.Error("the status can be set")
		}
		if a.Name != "metadata" {
			continue
		}
		for _, in := range a.NestedType.Attributes {
			if sets := in.Optional || in.Required; sets != (in.Name == "name" || in.Name == "labels" || in.Name == "annotations") {
				t.Errorf("metadata.%s: it can be set: %v", in.Name, sets)
			}
		}
	}
}

// Azure shows an ETag in the thing itself, and compares the one in a PUT. It is the one
// of the read right before, and the plan of an undo has an older one.
func TestAPutHasTheETagOfTheReadBefore(t *testing.T) {
	zone := thing(`"etag": {"type": "string"}, "size": {"type": "integer"}, "properties": {"type": "object", "properties": {"eTag": {"type": "string"}, "ttl": {"type": "integer"}, "provisioningState": {"type": "string"}}}`)
	x := newAPIOf(t, "azure", one(zone, zone, zone))
	put := x.rt.Updates[len(x.rt.Updates)-1:]
	if put[0].method != "PUT" {
		t.Fatal("the last way to change it is no PUT")
	}
	x.rt.Updates = put
	was := object{"thing": "a", "etag": "new", "size": 2, "properties": object{"e_tag": "in-new", "ttl": 1, "provisioning_state": "Succeeded"}}
	x.answers(200, `{}`)
	x.must(was, object{"thing": "a", "etag": "old", "size": 1, "properties": object{"e_tag": "in-old", "ttl": 1, "provisioning_state": "Updating"}})
	if b := x.got[0].body; !strings.Contains(b, `"etag":"new"`) || !strings.Contains(b, `"eTag":"in-new"`) || strings.Contains(b, "old") || strings.Contains(b, "provisioningState") {
		t.Errorf("the body is %s", b)
	}
}
