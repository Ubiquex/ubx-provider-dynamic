package cloudformation

import uschema "github.com/ubiquex/ubx-provider-dynamic/internal/schema"

// short has the types whose name goes without their service, as people know
// them from HashiCorp's provider: aws_instance, and not aws_ec2_instance.
//
// A short name can fit several types. AWS::SSO::Instance is an instance too.
// So a type has one only if it is in this list, and it is in this list only if
// it is what HashiCorp's provider has under that name. That way a name doesn't
// depend on what else AWS has, and a new type of AWS never takes a short one.
var short = map[string]string{
	"AWS::AutoScaling::LaunchConfiguration": "aws_launch_configuration",
	"AWS::Backup::BackupPlan":               "aws_backup_plan",
	"AWS::Backup::BackupSelection":          "aws_backup_selection",
	"AWS::Backup::BackupVault":              "aws_backup_vault",
	"AWS::Billing::BillingView":             "aws_billing_view",
	"AWS::EC2::CustomerGateway":             "aws_customer_gateway",
	"AWS::EC2::EC2Fleet":                    "aws_ec2_fleet",
	"AWS::EC2::EIP":                         "aws_eip",
	"AWS::EC2::EgressOnlyInternetGateway":   "aws_egress_only_internet_gateway",
	"AWS::EC2::FlowLog":                     "aws_flow_log",
	"AWS::EC2::Instance":                    "aws_instance",
	"AWS::EC2::InternetGateway":             "aws_internet_gateway",
	"AWS::EC2::KeyPair":                     "aws_key_pair",
	"AWS::EC2::LaunchTemplate":              "aws_launch_template",
	"AWS::EC2::NatGateway":                  "aws_nat_gateway",
	"AWS::EC2::NetworkAcl":                  "aws_network_acl",
	"AWS::EC2::NetworkInterface":            "aws_network_interface",
	"AWS::EC2::NetworkInterfaceAttachment":  "aws_network_interface_attachment",
	"AWS::EC2::NetworkInterfacePermission":  "aws_network_interface_permission",
	"AWS::EC2::PlacementGroup":              "aws_placement_group",
	"AWS::EC2::Route":                       "aws_route",
	"AWS::EC2::RouteTable":                  "aws_route_table",
	"AWS::EC2::SecurityGroup":               "aws_security_group",
	"AWS::EC2::Subnet":                      "aws_subnet",
	"AWS::EC2::VPC":                         "aws_vpc",
	"AWS::EC2::VolumeAttachment":            "aws_volume_attachment",
	"AWS::ODB::OdbNetwork":                  "aws_odb_network",
	"AWS::Redshift::RedshiftIdcApplication": "aws_redshift_idc_application",
	"AWS::WorkSpaces::WorkspacesPool":       "aws_workspaces_pool",
}

// NameOf is the name of a type of AWS in this provider: aws_, the service and
// the type, or the short name if it has one.
func NameOf(typeName string) string {
	if name := short[typeName]; name != "" {
		return name
	}
	service, resource := SplitTypeName(typeName)
	return "aws_" + uschema.ToSnakeCase(service) + "_" + uschema.ToSnakeCase(resource)
}
