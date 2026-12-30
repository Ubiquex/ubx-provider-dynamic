package standin

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// queue is a type in the way that a snapshot writes it, empty fields included.
const queue = `{"AWS::Test::Queue": {
 "typeName": "AWS::Test::Queue",
 "properties": {
  "Arn": {"$ref": "", "type": "string", "items": null},
  "Name": {"$ref": "", "type": "string", "items": null},
  "Size": {"$ref": "", "type": "integer", "items": null},
  "Rule": {"$ref": "#/definitions/Rule", "type": "", "items": null}},
 "definitions": {"Rule": {"$ref": "", "type": "object", "properties": {"Days": {"$ref": "", "type": "integer"}, "Id": {"$ref": "", "type": "string"}, "Kind": {"$ref": "", "type": "string"}}, "required": ["Days"]}},
 "required": ["Rule"],
 "readOnlyProperties": ["/properties/Arn", "/properties/Rule/Id"],
 "createOnlyProperties": ["/properties/Name", "/properties/Rule/Kind"],
 "primaryIdentifier": ["/properties/Arn"]}}`

// The actions and the order of the answers are from the documentation of Cloud
// Control: https://docs.aws.amazon.com/cloudcontrolapi/latest/APIReference/API_Operations.html
func TestCloudControl(t *testing.T) {
	call := calls(t, "AWS::Test::Queue", queue)
	const create, change, read, remove, ask = "CreateResource", "UpdateResource", "GetResource", "DeleteResource", "GetResourceRequestStatus"
	token := func(op string) map[string]string {
		return map[string]string{"RequestToken": "AWS::Test::Queue " + op}
	}
	for _, x := range []struct {
		does, action string
		in           map[string]string
		status       int
		answer       string
	}{
		{"no rule", create, map[string]string{"DesiredState": `{"Name":"q"}`}, 400, "Rule is required"},
		{"a name in another spelling", create, map[string]string{"DesiredState": `{"Rule":{"days":1}}`}, 400, "only Days"},
		{"what only the API sets", create, map[string]string{"DesiredState": `{"Rule":{"Days":1,"Id":"x"}}`}, 400, "Rule/Id is only for reading"},
		{"a create", create, map[string]string{"DesiredState": `{"Name":"q","Rule":{"Days":1}}`}, 200, "IN_PROGRESS"},
		{"a question too early", ask, token("CREATE"), 200, "IN_PROGRESS"},
		{"a question", ask, token("CREATE"), 200, `"Identifier":"arn-1001"`},
		{"a read", read, map[string]string{"Identifier": "arn-1001"}, 200, `\"Days\":1`},
		{"a read of another", read, map[string]string{"Identifier": "q"}, 400, "ResourceNotFoundException"},
		{"no change", change, map[string]string{"Identifier": "arn-1001", "PatchDocument": `null`}, 400, "nothing to change"},
		{"a change of the name", change, map[string]string{"Identifier": "arn-1001", "PatchDocument": `[{"op":"replace","path":"/Name","value":"p"}]`}, 400, "Name"},
		{"a change of what is fixed inside", change, map[string]string{"Identifier": "arn-1001", "PatchDocument": `[{"op":"replace","path":"/Rule","value":{"Days":2,"Kind":"k"}}]`}, 400, "Rule/Kind can't be changed"},
		{"a change", change, map[string]string{"Identifier": "arn-1001", "PatchDocument": `[{"op":"replace","path":"/Rule","value":{"Days":2}}]`}, 200, "IN_PROGRESS"},
		{"a question too early", ask, token("UPDATE"), 200, "IN_PROGRESS"},
		{"a question", ask, token("UPDATE"), 200, "SUCCESS"},
		{"a read of the change", read, map[string]string{"Identifier": "arn-1001"}, 200, `\"Days\":2,\"Id\":\"example\"`},
		{"a delete", remove, map[string]string{"Identifier": "arn-1001"}, 200, "IN_PROGRESS"},
		{"a question too early", ask, token("DELETE"), 200, "IN_PROGRESS"},
		{"a question", ask, token("DELETE"), 200, "SUCCESS"},
		{"a read of what is gone", read, map[string]string{"Identifier": "arn-1001"}, 400, "ResourceNotFoundException"},
	} {
		if status, answer := call(x.action, x.in); status != x.status || !strings.Contains(answer, x.answer) {
			t.Errorf("%s: got %d %s, want %d and %s", x.does, status, answer, x.status, x.answer)
		}
	}
}

// calls starts a stand-in for one type and returns how to ask it something.
func calls(t *testing.T, typeName, schema string) func(action string, in map[string]string) (int, string) {
	t.Helper()
	c, err := NewCloudControl([]byte(schema))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(c)
	t.Cleanup(srv.Close)
	return func(action string, in map[string]string) (int, string) {
		t.Helper()
		in["TypeName"] = typeName
		raw, _ := json.Marshal(in)
		req, _ := http.NewRequest("POST", srv.URL, strings.NewReader(string(raw)))
		req.Header.Set("Content-Type", "application/x-amz-json-1.0")
		req.Header.Set("X-Amz-Target", "CloudApiService."+action)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		out, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(out)
	}
}

func TestFullest(t *testing.T) {
	c, err := NewCloudControl([]byte(queue))
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range []struct {
		make func() (Input, error)
		want string
	}{
		{func() (Input, error) { return c.Type("AWS::Test::Queue").Smallest("", "", "") }, `{"Rule":{"Days":1}}`},
		{func() (Input, error) { return c.Type("AWS::Test::Queue").Fullest("", "", "") }, `{"Name":"example","Rule":{"Days":1,"Kind":"example"},"Size":1}`},
	} {
		in, err := x.make()
		if err != nil {
			t.Fatal(err)
		}
		if got, _ := json.Marshal(in.Body); string(got) != x.want {
			t.Errorf("got %s, want %s", got, x.want)
		}
	}
}

// The answers to a patch are the ones that people got from AWS:
// https://github.com/hashicorp/terraform-provider-aws/issues/50629 and
// https://github.com/go-to-k/cdkd/issues/4423
func TestCloudControlHides(t *testing.T) {
	call := calls(t, "AWS::Test::Login", `{"AWS::Test::Login": {
 "typeName": "AWS::Test::Login",
 "properties": {"Id": {"type": "string"}, "Password": {"type": "string"}, "Host": {"type": "string"}, "Token": {"type": "string"},
  "User": {"type": "object", "properties": {"Name": {"type": "string"}, "Key": {"type": "string"}}, "required": ["Name", "Key"]},
  "Labels": {"type": "object", "patternProperties": {".*": {"type": "string"}}, "additionalProperties": false}},
 "readOnlyProperties": ["/properties/Id"], "createOnlyProperties": ["/properties/Token"],
 "writeOnlyProperties": ["/properties/Password", "/properties/Token", "/properties/User/Key"],
 "primaryIdentifier": ["/properties/Id"],
 "handlers": {"create": {}, "read": {}, "update": {}}}}`)
	patch := func(ops string) map[string]string {
		return map[string]string{"Identifier": "id-1001", "PatchDocument": ops}
	}
	for _, x := range []struct {
		does, action string
		in           map[string]string
		status       int
		answer       string
	}{
		{"a create", "CreateResource", map[string]string{"DesiredState": `{"Host":"h","Password":"p","Token":"t","User":{"Name":"n","Key":"k"},"Labels":{"any":"thing"}}`}, 200, "IN_PROGRESS"},
		{"a question too early", "GetResourceRequestStatus", map[string]string{"RequestToken": "AWS::Test::Login CREATE"}, 200, "IN_PROGRESS"},
		{"a question", "GetResourceRequestStatus", map[string]string{"RequestToken": "AWS::Test::Login CREATE"}, 200, "SUCCESS"},
		{"a read", "GetResource", patch(""), 200, `"Properties":"{\"Host\":\"h\",\"Id\":\"id-1001\",\"Labels\":{\"any\":\"thing\"},\"User\":{\"Name\":\"n\"}}"`},
		{"a replace", "UpdateResource", patch(`[{"op":"replace","path":"/Password","value":"q"}]`), 400, "writeOnlyProperties [/Password] can only be updated using 'add' operation"},
		{"a remove", "UpdateResource", patch(`[{"op":"remove","path":"/Password"}]`), 400, "can only be updated using 'add' operation"},
		{"a replace around one", "UpdateResource", patch(`[{"op":"replace","path":"/User","value":{"Name":"n","Key":"k"}}]`), 400, "writeOnlyProperties [/User/Key]"},
		{"an add without a required one", "UpdateResource", patch(`[{"op":"add","path":"/User","value":{"Name":"m"}}]`), 400, "User.Key is required"},
		{"a fixed one with the same value", "UpdateResource", patch(`[{"op":"add","path":"/Token","value":"t"}]`), 400, "Token can't be changed"},
		{"a change of something else", "UpdateResource", patch(`[{"op":"replace","path":"/Host","value":"i"}]`), 200, "IN_PROGRESS"},
		{"an add", "UpdateResource", patch(`[{"op":"add","path":"/Password","value":"q"}]`), 200, "IN_PROGRESS"},
		{"what AWS can't do with it", "DeleteResource", patch(""), 400, "AWS::Test::Login has no Delete"},
	} {
		if status, answer := call(x.action, x.in); status != x.status || !strings.Contains(strings.ReplaceAll(answer, `\u003c`, "<"), x.answer) {
			t.Errorf("%s: got %d %s, want %d and %s", x.does, status, answer, x.status, x.answer)
		}
	}
}
