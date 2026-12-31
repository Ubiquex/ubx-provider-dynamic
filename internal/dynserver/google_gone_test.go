package dynserver

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// A version of a secret is made by a method of the secret, and it is destroyed and
// not deleted: its number stays, and can be read for ever.
const version = `{"name": "secretmanager", "rootUrl": "https://secretmanager.googleapis.com/", "servicePath": "", "schemas": {
	 "Secret": {"type": "object", "properties": {"name": {"type": "string"}}},
	 "SecretVersion": {"type": "object", "properties": {"name": {"type": "string", "description": "Output only. The resource name of the SecretVersion in the format projects/*/secrets/*/versions/*. SecretVersion IDs in a Secret start at 1 and are incremented for each subsequent version of the secret."},
	   "state": {"type": "string", "description": "Output only. The current state.", "enum": ["STATE_UNSPECIFIED", "ENABLED", "DISABLED", "DESTROYED"]},
	   "scheduledDestroyTime": {"type": "string", "description": "Optional. Output only. Scheduled destroy time."}}},
	 "AddSecretVersionRequest": {"type": "object", "properties": {"payload": {"$ref": "SecretPayload", "description": "Required. The secret payload."}}},
	 "SecretPayload": {"type": "object", "properties": {"data": {"type": "string", "format": "byte"}}}},
	 "resources": {"projects": {"resources": {"secrets": {"methods": {
	   "addVersion": {"httpMethod": "POST", "path": "v1/{+parent}:addVersion", "flatPath": "v1/projects/{projectsId}/secrets/{secretsId}:addVersion", "request": {"$ref": "AddSecretVersionRequest"}, "response": {"$ref": "SecretVersion"}}},
	  "resources": {"versions": {"methods": {
	   "get": {"httpMethod": "GET", "path": "v1/{+name}", "flatPath": "v1/projects/{projectsId}/secrets/{secretsId}/versions/{versionsId}", "response": {"$ref": "SecretVersion"}},
	   "destroy": {"httpMethod": "POST", "path": "v1/{+name}:destroy", "flatPath": "v1/projects/{projectsId}/secrets/{secretsId}/versions/{versionsId}:destroy", "response": {"$ref": "SecretVersion"}},
	   "disable": {"httpMethod": "POST", "path": "v1/{+name}:disable", "flatPath": "v1/projects/{projectsId}/secrets/{secretsId}/versions/{versionsId}:disable", "response": {"$ref": "SecretVersion"}}}}}}}}}}`

func TestAVersionOfASecretIsDestroyed(t *testing.T) {
	const at = "/v1/projects/p/secrets/s"
	enabled := says{code: 200, body: `{"name": "projects/7/secrets/s/versions/3", "state": "ENABLED"}`}
	x := newGoogle(t, version)
	x.script(map[string][]says{"POST " + at + ":addVersion": {enabled}, "GET " + at + "/versions/3": {enabled}})
	made := x.must(nil, object{"project": "p", "secret_id": "s", "version_id": "?", "name": "?", "state": "?", "scheduled_destroy_time": "?", "payload": object{"data": "bWFkZSB1cA=="}})
	if made["version_id"] != "3" || made["state"] != "ENABLED" {
		t.Errorf("the state has %v", made)
	}
	if n := x.asked("POST " + at + ":addVersion"); n != 1 {
		t.Errorf("%d versions were made", n)
	}

	// The API never shows the value, so a read leaves it as it is, and another
	// value is another version.
	if got := x.read(made); !sameJSON(inJSON(got["payload"]), `{"data": "bWFkZSB1cA=="}`) {
		t.Errorf("after a read the payload is %v", got["payload"])
	}
	if got := x.replaces(made, x.with(made, object{"payload": object{"data": "b3RoZXI="}})); got == "" {
		t.Error("a plan says that the value of a version can be changed")
	}

	for what, gone := range map[string]says{
		"destroyed":             {code: 200, body: `{"name": "projects/7/secrets/s/versions/3", "state": "DESTROYED"}`},
		"about to be destroyed": {code: 200, body: `{"name": "projects/7/secrets/s/versions/3", "state": "DISABLED", "scheduledDestroyTime": "2026-01-02T03:04:05Z"}`},
	} {
		x.script(map[string][]says{"POST " + at + "/versions/3:destroy": {gone}, "GET " + at + "/versions/3": {gone}})
		if got := x.read(made); got != nil {
			t.Errorf("%s: a read finds %v", what, got)
		}
		x.must(made, nil)
		if n := x.asked("POST " + at + "/versions/3:destroy"); n != 1 {
			t.Errorf("%s: it was destroyed %d times", what, n)
		}
	}

	// One that is only disabled is still there.
	x.script(map[string][]says{"GET " + at + "/versions/3": {{code: 200, body: `{"name": "projects/7/secrets/s/versions/3", "state": "DISABLED"}`}}})
	if got := x.read(made); got == nil || got["state"] != "DISABLED" {
		t.Errorf("a disabled version is read as %v", got)
	}
}

// A service is there all the time, and is enabled for a project or not.
const services = `{"name": "serviceusage", "rootUrl": "https://serviceusage.googleapis.com/", "servicePath": "", "schemas": {
	 "Service": {"type": "object", "properties": {"name": {"type": "string"}, "state": {"type": "string", "enum": ["STATE_UNSPECIFIED", "DISABLED", "ENABLED"]}}},
	 "Empty": {"type": "object", "properties": {}},
	 "Operation": {"type": "object", "properties": {"name": {"type": "string"}, "done": {"type": "boolean"}, "error": {"type": "object"}, "response": {"type": "object"}}}},
	 "resources": {
	  "services": {"methods": {
	   "get": {"httpMethod": "GET", "path": "v1/{+name}", "flatPath": "v1/{v1Id}/{v1Id1}/services/{servicesId}", "response": {"$ref": "Service"}},
	   "enable": {"httpMethod": "POST", "path": "v1/{+name}:enable", "flatPath": "v1/{v1Id}/{v1Id1}/services/{servicesId}:enable", "request": {"$ref": "Empty"}, "response": {"$ref": "Operation"}},
	   "disable": {"httpMethod": "POST", "path": "v1/{+name}:disable", "flatPath": "v1/{v1Id}/{v1Id1}/services/{servicesId}:disable", "request": {"$ref": "Empty"}, "response": {"$ref": "Operation"}}}},
	  "operations": {"methods": {"get": {"httpMethod": "GET", "path": "v1/{+name}", "flatPath": "v1/operations/{operationsId}", "response": {"$ref": "Operation"}}}}}}`

func TestAServiceIsEnabledAndDisabled(t *testing.T) {
	const at = "/v1/projects/p/services/run.googleapis.com"
	state := func(is string) says {
		return says{code: 200, body: `{"name": "projects/7/services/run.googleapis.com", "state": "` + is + `"}`}
	}
	on, off, done := state("ENABLED"), state("DISABLED"), says{code: 200, body: `{"name": "operations/1", "done": true, "response": {}}`}
	planned := object{"project": "p", "service_id": "run.googleapis.com", "name": "?", "state": "?"}

	x := newGoogle(t, services)
	x.whole = true
	x.script(map[string][]says{"GET " + at: {off, on}, "POST " + at + ":enable": {done}})
	made := x.must(nil, planned)
	if made["state"] != "ENABLED" || x.asked("POST "+at+":enable") != 1 {
		t.Errorf("the state has %v, and it was enabled %d times", made, x.asked("POST "+at+":enable"))
	}

	// Somebody else has enabled it. A create that takes it over would disable it
	// for them one day.
	x.script(map[string][]says{"GET " + at: {on}})
	if _, refused := x.apply(nil, planned); !strings.Contains(refused, "already") {
		t.Error("a create takes over a service that is enabled")
	}

	x.script(map[string][]says{"GET " + at: {off}, "POST " + at + ":disable": {done}})
	x.must(made, nil)
	if x.asked("POST "+at+":disable") != 1 {
		t.Error("a delete doesn't disable it")
	}
	if got := x.read(made); got != nil {
		t.Errorf("a disabled service is read as %v", got)
	}
}

// The marks of a create and of a change are about one property: Azure writes read
// and create at the size of an elastic SAN in the one, and update in the other.
func TestTheMarksOfACreateAndAChangeCountTogether(t *testing.T) {
	whole := thing(`"size": {"type": "integer", "x-ms-mutability": ["read", "create"]}, "zone": {"type": "string", "x-ms-mutability": ["read", "create"]}`)
	x := newAPI(t, one(whole, thing(`"size": {"type": "integer", "x-ms-mutability": ["update"]}`), whole))
	had := object{"thing": "a", "size": 1, "zone": "z"}
	if got := x.replaces(had, x.with(had, object{"size": 2})); got != "" {
		t.Errorf("%s is said to be fixed", got)
	}
	if got := x.replaces(had, x.with(had, object{"zone": "y"})); got != "zone" {
		t.Errorf("%q is said to be fixed, and not the zone", got)
	}
	x.answers(200, `{"size": 5, "zone": "z"}`)
	if got := x.read(had); fmt.Sprint(got["size"]) != "5" {
		t.Errorf("a read hides the size: %v", got)
	}
}

func inJSON(v any) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}
