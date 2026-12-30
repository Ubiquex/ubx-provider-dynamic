package dynserver

import "testing"

// machine is a type in the way of Azure: the path has the name, one operation
// creates and changes, and the names are in camel case at every depth.
const machine = `{"openapi": "3.0.0", "info": {"title": "t", "version": "2025-01-01"},
 "paths": {"/groups/{groupName}/machines/{machineName}": {
  "parameters": [{"name": "groupName", "in": "path", "required": true, "schema": {"type": "string"}}, {"name": "machineName", "in": "path", "required": true, "schema": {"type": "string"}}],
  "get": {"responses": {"200": {"description": "ok", "content": {"application/json": {"schema": {"$ref": "#/components/schemas/Machine"}}}}}},
  "put": {"requestBody": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/Machine"}}}}, "responses": {"200": {"description": "ok", "content": {"application/json": {"schema": {"$ref": "#/components/schemas/Machine"}}}}}},
  "delete": {"responses": {"200": {"description": "ok"}}}}},
 "components": {"schemas": {
  "Machine": {"type": "object", "properties": {
   "osType": {"type": "string"},
   "tags": {"type": "object", "additionalProperties": {"type": "string"}},
   "userAssignedIdentities": {"type": "object", "additionalProperties": {"type": "object", "properties": {"clientName": {"type": "string"}}}},
   "openSettings": {"type": "object"},
   "properties": {"type": "object", "properties": {
    "hardwareProfile": {"type": "object", "properties": {"vmSize": {"type": "string"}, "vCPUs": {"type": "integer"}}},
    "dataDisks": {"type": "array", "items": {"type": "object", "properties": {"diskSizeGB": {"type": "integer"}, "sharedVM": {"$ref": "#/components/schemas/Shared"}}}}}}}},
  "Shared": {"allOf": [{"type": "object", "properties": {"maxReplicas": {"type": "integer"}}}]}}}}`

func TestNamesGoOutAndComeBackAsTheAPIHasThem(t *testing.T) {
	x := newAPI(t, machine)
	inAPI := `{"osType": "Linux", "tags": {"costCenter": "a", "cost_center": "b"},
	 "userAssignedIdentities": {"/subscriptions/x/myId": {"clientName": "c"}}, "openSettings": {"someKey": {"other_key": 1}},
	 "properties": {"hardwareProfile": {"vmSize": "small", "vCPUs": 2}, "dataDisks": [{"diskSizeGB": 3, "sharedVM": {"maxReplicas": 4}}]}}`
	thing := object{
		"groupName": "g", "machineName": "m", "os_type": "Linux", "tags": object{"costCenter": "a", "cost_center": "b"},
		"user_assigned_identities": object{"/subscriptions/x/myId": object{"client_name": "c"}},
		"open_settings":            object{"someKey": object{"other_key": 1}},
		"properties": object{
			"hardware_profile": object{"vm_size": "small", "v_cpus": 2},
			"data_disks":       []any{object{"disk_size_gb": 3, "shared_vm": object{"max_replicas": 4}}},
		},
	}
	state := x.answers(200, inAPI).must(nil, thing)
	x.was(request{"PUT", "/groups/g/machines/m", inAPI})
	equal(t, "the state after the create", state, thing)
	equal(t, "the state after a read", x.read(state), thing)
}
