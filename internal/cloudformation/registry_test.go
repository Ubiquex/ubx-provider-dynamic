package cloudformation

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// registry has the few schemas of AWS in testdata, as a snapshot keeps them.
func registry(t *testing.T) map[string]*ResourceSchema {
	t.Helper()
	names, _ := filepath.Glob("testdata/registry/*.json")
	files := map[string]*ResourceSchema{}
	for _, name := range names {
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		rs, err := ParseResourceSchema(raw)
		if err != nil {
			t.Fatal(err)
		}
		files[rs.TypeName] = rs
	}
	raw, err := json.Marshal(files)
	if err != nil {
		t.Fatal(err)
	}
	var kept map[string]*ResourceSchema
	if err := json.Unmarshal(raw, &kept); err != nil {
		t.Fatal(err)
	}
	return kept
}

func TestTheSnapshotKeepsWhatAWSSays(t *testing.T) {
	files := registry(t)
	ad := files["AWS::DirectoryService::SimpleAD"]
	if !slices.Equal(ad.WriteOnlyProperties, []string{"/properties/Password"}) || len(ad.Handlers) != 5 || string(ad.AdditionalProperties) != "false" ||
		string(ad.Definitions["Tag"].AdditionalProperties) != "false" {
		t.Errorf("SimpleAD: %v %v %s", ad.WriteOnlyProperties, ad.Handlers, ad.AdditionalProperties)
	}
	attributes := files["AWS::IoT::Thing"].Definitions["AttributePayload"].Properties["Attributes"]
	if len(attributes.PatternProperties) != 1 {
		t.Errorf("the attributes of a Thing: %+v", attributes)
	}
}

func TestWhatIsNotOffered(t *testing.T) {
	files := registry(t)
	built, notes, err := Build(files)
	if err != nil {
		t.Fatal(err)
	}
	missing := map[string]string{"AWS::SQS::QueuePolicy": "read", "AWS::Route53::RecordSetGroup": "create, read, delete"}
	notes = slices.DeleteFunc(notes, func(n Note) bool { return !strings.HasPrefix(n.Detail, "not offered") })
	if len(built) != len(files)-len(missing) || len(notes) != len(missing) {
		t.Errorf("%d of %d types are offered: %v", len(built), len(files), notes)
	}
	for _, n := range notes {
		if n.Detail != "not offered, because AWS has no "+missing[n.TypeName]+" for it" {
			t.Errorf("%s: %s", n.TypeName, n.Detail)
		}
	}

	// A snapshot from before the handlers were kept doesn't say what a type
	// lacks, and all of them are offered as they were.
	for _, rs := range files {
		rs.Handlers = nil
	}
	if built, _, err = Build(files); err != nil || len(built) != len(files) {
		t.Errorf("without handlers %d of %d types are offered: %v", len(built), len(files), err)
	}
}

func TestUnknownType(t *testing.T) {
	for typeName, realName := range map[string]string{
		"aws_iam_policy": "AWS::IAM::Policy", "aws_sqs_queue_policy": "AWS::SQS::QueuePolicy", "aws_sns_topic_policy": "AWS::SNS::TopicPolicy",
		"aws_route53_record_set_group": "AWS::Route53::RecordSetGroup", "aws_amazon_mq_configuration_association": "AWS::AmazonMQ::ConfigurationAssociation",
	} {
		if NameOf(realName) != typeName || instead[typeName] == "" {
			t.Errorf("%s is %s, and it has the hint %q", realName, NameOf(realName), instead[typeName])
		}
	}
	if len(instead) != 5 {
		t.Errorf("there are %d hints, and 5 are checked here", len(instead))
	}
	known := map[string]bool{}
	for _, realName := range []string{"AWS::IAM::ManagedPolicy", "AWS::IAM::RolePolicy", "AWS::IAM::UserPolicy", "AWS::IAM::GroupPolicy",
		"AWS::SQS::QueueInlinePolicy", "AWS::SNS::TopicInlinePolicy", "AWS::Route53::RecordSet", "AWS::AmazonMQ::Broker"} {
		known[NameOf(realName)] = true
	}
	for typeName, hint := range instead {
		for _, name := range regexp.MustCompile(`aws_\w+`).FindAllString(hint, -1) {
			if !known[name] {
				t.Errorf("the hint for %s names %s, and there is no such type", typeName, name)
			}
		}
		if text := UnknownType(typeName).Error(); !strings.HasSuffix(text, "Use "+hint) {
			t.Error(text)
		}
	}
	if text := UnknownType("aws_nothing").Error(); text != `unknown resource type "aws_nothing"` {
		t.Error(text)
	}
}
