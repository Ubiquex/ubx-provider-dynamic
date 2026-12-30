package cloudformation

import "fmt"

// instead has types that people ask for and that AWS can't read, so that they
// aren't offered, each with what does the same.
//
// Every pair is from AWS's documentation of the two types. Three that AWS can't
// read either aren't here, because nothing takes their place:
// AWS::EC2::NetworkAclEntry, AWS::EC2::VPNGatewayRoutePropagation and
// AWS::AppSync::GraphQLSchema.
var instead = map[string]string{
	"aws_iam_policy":                          "aws_iam_managed_policy for a policy of its own, or aws_iam_role_policy, aws_iam_user_policy or aws_iam_group_policy for one inside a role, a user or a group",
	"aws_sqs_queue_policy":                    "aws_sqs_queue_inline_policy, one for each queue",
	"aws_sns_topic_policy":                    "aws_sns_topic_inline_policy, one for each topic",
	"aws_route53_record_set_group":            "aws_route53_record_set, one for each record",
	"aws_amazon_mq_configuration_association": "the attribute configuration of aws_amazon_mq_broker",
}

// UnknownType is the error for a type that the provider doesn't have. It says
// what to take in its place, if there is something.
func UnknownType(typeName string) error {
	if other := instead[typeName]; other != "" {
		return fmt.Errorf("unknown resource type %q: AWS has no way to read it, so it can't be managed. Use %s", typeName, other)
	}
	return fmt.Errorf("unknown resource type %q", typeName)
}
