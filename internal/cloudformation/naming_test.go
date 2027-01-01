package cloudformation

import (
	"os"
	"strings"
	"testing"
)

// TestNameOf has the names that were given twice up to v4.0.0. The type that
// came second in the alphabet wasn't there.
func TestNameOf(t *testing.T) {
	files := map[string]*ResourceSchema{}
	want := map[string]string{
		"AWS::EC2::Route":                        "aws_route",
		"AWS::ApiGatewayV2::Route":               "aws_api_gateway_v2_route",
		"AWS::AppMesh::Route":                    "aws_app_mesh_route",
		"AWS::RefactorSpaces::Route":             "aws_refactor_spaces_route",
		"AWS::EC2::Instance":                     "aws_instance",
		"AWS::SSO::Instance":                     "aws_sso_instance",
		"AWS::SCN::Instance":                     "aws_scn_instance", // newer than v4.0.0
		"AWS::EC2::SecurityGroup":                "aws_security_group",
		"AWS::ElastiCache::SecurityGroup":        "aws_elasti_cache_security_group",
		"AWS::OpenSearchServerless::VpcEndpoint": "aws_open_search_serverless_vpc_endpoint",
		"AWS::SQS::Queue":                        "aws_sqs_queue",
	}
	for typeName, name := range want {
		if got := NameOf(typeName); got != name {
			t.Errorf("%s is %s and not %s", typeName, got, name)
		}
		files[typeName] = &ResourceSchema{TypeName: typeName, Properties: map[string]*rawSchema{"Name": {Type: "string"}}}
	}
	built, _, err := Build(files)
	if err != nil {
		t.Fatal(err)
	}
	for typeName, name := range want {
		if built[name] == nil || built[name].TypeName != typeName {
			t.Errorf("%s isn't %s", name, typeName)
		}
	}
}

// TestShortNames checks the list against the names of HashiCorp's provider: a
// short name that isn't one of them is one that nobody knows. The names are those of
// hashicorp/aws 6.54.0, as its GetProviderSchema says.
func TestShortNames(t *testing.T) {
	names, err := os.ReadFile("testdata/hashicorp-aws-resource-names.txt")
	if err != nil {
		t.Fatal(err)
	}
	known := map[string]bool{}
	for _, name := range strings.Fields(string(names)) {
		known[name] = true
	}
	owner := map[string]string{}
	for typeName, name := range short {
		if !known[name] {
			t.Errorf("%s: HashiCorp's provider has no %s", typeName, name)
		}
		if owner[name] != "" {
			t.Errorf("%s belongs to %s and to %s", name, owner[name], typeName)
		}
		owner[name] = typeName
	}
}

func TestTwoTypesWithOneName(t *testing.T) {
	files := map[string]*ResourceSchema{}
	for _, typeName := range []string{"AWS::MQ::Broker", "AWS::Mq::Broker"} {
		files[typeName] = &ResourceSchema{TypeName: typeName, Properties: map[string]*rawSchema{"Name": {Type: "string"}}}
	}
	_, _, err := Build(files)
	if err == nil || !strings.Contains(err.Error(), "AWS::MQ::Broker and AWS::Mq::Broker are both called aws_mq_broker") {
		t.Errorf("the error is %v", err)
	}
}
