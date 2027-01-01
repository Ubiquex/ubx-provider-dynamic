package typename

import (
	"regexp"
	"slices"
	"strings"
)

// The APIs of Google are many, and two of them can have the same path. So an
// address of Google has the host of the API in front, as in
// //run.googleapis.com/v2/projects/{}/locations/{}/services/{}.
//
// A name has the API, and then the words of the address without the project and
// the place. The names after the first say the place, right behind the API:
// google_compute_address and google_compute_global_address. A version that isn't
// stable is always in the name, and so is the place then: google_compute_beta_address.

func hosted(address string) bool { return strings.HasPrefix(address, "//") }

// googleVersion is what stands for a version in an address of Google.
// stableGoogle is a version that people use: v1b3 is the only one of Dataflow.
var (
	googleVersion = regexp.MustCompile(`^(v\d+(p\d+)?((alpha|beta)\d*[a-z]?|b\d+)?|alpha|beta)$`)
	stableGoogle  = regexp.MustCompile(`^v\d+(b\d+)?$`)
)

// containers are the places that a thing of Google can be in.
var containers = map[string]string{
	"projects": "project", "locations": "location", "regions": "region", "zones": "zone",
	"organizations": "organization", "folders": "folder", "billingAccounts": "billing_account",
}

func googleNames(address string) []string {
	segments := strings.Split(strings.TrimPrefix(address, "//"), "/")
	host, _, _ := strings.Cut(segments[0], ".")
	segments = segments[1:]
	var ver string
	if i := slices.IndexFunc(segments, googleVersion.MatchString); i >= 0 {
		ver = segments[i]
		if host == "www" && i > 0 {
			host = segments[i-1]
		}
		segments = segments[i+1:]
	}
	api := split(host)
	if known := apis[host]; known != "" {
		api = strings.Split(known, "_")
	}
	if host == "dialogflow" && strings.HasPrefix(ver, "v3") {
		api = []string{"dialogflow", "cx"} // another product than that of v2
	}

	var where []string
	for len(segments) >= 2 {
		if len(segments) > 2 && containers[segments[0]] != "" && strings.Contains(segments[1], "{") {
			where, segments = append(where, containers[segments[0]]), segments[2:]
		} else if segments[0] == "global" || len(segments) > 2 && segments[0] == "locations" && segments[1] == "global" {
			where, segments = append(where, "global"), segments[1:]
			if segments[0] == "global" {
				segments = segments[1:]
			}
		} else {
			break
		}
	}
	if len(where) > 1 && where[0] == "project" {
		where = where[1:]
	}

	var words []string
	for i, s := range segments {
		followed := i+1 < len(segments) && !strings.Contains(segments[i+1], "{")
		if strings.Contains(s, "{") || followed && empty[s] {
			continue
		}
		next := split(s)
		if whole := writtenGoogle[host][s]; whole != "" {
			next = strings.Split(whole, "_")
		}
		words = join(words, singular(next))
	}
	places := [][]string{nil}
	if len(where) > 0 {
		places = append(places, where[:1])
	}
	if len(where) > 1 {
		places = append(places, where)
	}
	vers := [][]string{{ver}}
	if stableGoogle.MatchString(ver) {
		vers = [][]string{nil, {ver}}
	}
	var out []string
	for _, v := range vers {
		for _, place := range places {
			name := join([]string{"google"}, api)
			name = append(append(name, v...), strings.Split(strings.Join(place, "_"), "_")...)
			name = slices.DeleteFunc(name, func(w string) bool { return w == "" })
			if n := strings.Join(join(name, words), "_"); !slices.Contains(out, n) {
				out = append(out, n)
			}
		}
	}
	return out
}

// Apart is that a thing of Google isn't in a project, but in an organization, a
// folder or a billing account. If a project can have it too, that one has the
// short name.
func Apart(address string) bool { return hosted(address) && !strings.Contains(address, "/projects/{}") }

// writtenGoogle has the segments that an API shortens and nobody else does.
var writtenGoogle = map[string]map[string]string{
	"storage": {"b": "bucket", "o": "object"},
}

// apis has the APIs whose name is written together, or that people know by
// another one.
var apis = map[string]string{
	"accesscontextmanager":      "access_context_manager",
	"agentidentity":             "agent_identity",
	"agentregistry":             "agent_registry",
	"aiplatform":                "vertex_ai",
	"analyticshub":              "analytics_hub",
	"androiddeviceprovisioning": "android_device_provisioning",
	"androidenterprise":         "android_enterprise",
	"androidmanagement":         "android_management",
	"apigateway":                "api_gateway",
	"apihub":                    "api_hub",
	"apikeys":                   "api_keys",
	"appengine":                 "app_engine",
	"apphub":                    "app_hub",
	"artifactregistry":          "artifact_registry",
	"assuredworkloads":          "assured_workloads",
	"backupdr":                  "backup_dr",
	"baremetalsolution":         "bare_metal_solution",
	"bigqueryconnection":        "bigquery_connection",
	"bigquerydatapolicy":        "bigquery_data_policy",
	"bigquerydatatransfer":      "bigquery_data_transfer",
	"bigqueryreservation":       "bigquery_reservation",
	"bigtableadmin":             "bigtable",
	"billingbudgets":            "billing_budgets",
	"binaryauthorization":       "binary_authorization",
	"blockchainnodeengine":      "blockchain_node_engine",
	"certificatemanager":        "certificate_manager",
	"chromemanagement":          "chrome_management",
	"cloudasset":                "cloud_asset",
	"cloudbilling":              "billing",
	"cloudbuild":                "cloud_build",
	"cloudchannel":              "cloud_channel",
	"cloudcontrolspartner":      "cloud_controls_partner",
	"clouddeploy":               "cloud_deploy",
	"cloudfunctions":            "cloud_functions",
	"cloudidentity":             "cloud_identity",
	"cloudkms":                  "kms",
	"cloudnumberregistry":       "cloud_number_registry",
	"cloudquotas":               "cloud_quotas",
	"cloudresourcemanager":      "resource_manager",
	"cloudscheduler":            "cloud_scheduler",
	"cloudsupport":              "cloud_support",
	"cloudtasks":                "cloud_tasks",
	"config":                    "infra_manager",
	"contactcenteraiplatform":   "contact_center_ai_platform",
	"contactcenterinsights":     "contact_center_insights",
	"containeranalysis":         "container_analysis",
	"contentwarehouse":          "content_warehouse",
	"datacatalog":               "data_catalog",
	"dataflow":                  "dataflow",
	"datafusion":                "data_fusion",
	"datalineage":               "data_lineage",
	"datamigration":             "data_migration",
	"datapipelines":             "data_pipelines",
	"deploymentmanager":         "deployment_manager",
	"developerconnect":          "developer_connect",
	"discoveryengine":           "discovery_engine",
	"documentai":                "document_ai",
	"essentialcontacts":         "essential_contacts",
	"file":                      "filestore",
	"firebaseappcheck":          "firebase_app_check",
	"firebaseappdistribution":   "firebase_app_distribution",
	"firebaseapphosting":        "firebase_app_hosting",
	"firebasedatabase":          "firebase_database",
	"firebasedataconnect":       "firebase_data_connect",
	"firebaserules":             "firebase_rules",
	"gkebackup":                 "gke_backup",
	"gkehub":                    "gke_hub",
	"gkeonprem":                 "gke_on_prem",
	"hypercomputecluster":       "hypercompute_cluster",
	"identitytoolkit":           "identity_toolkit",
	"managedidentities":         "managed_identities",
	"managedkafka":              "managed_kafka",
	"migrationcenter":           "migration_center",
	"modelarmor":                "model_armor",
	"networkconnectivity":       "network_connectivity",
	"networkmanagement":         "network_management",
	"networksecurity":           "network_security",
	"networkservices":           "network_services",
	"oracledatabase":            "oracle_database",
	"orgpolicy":                 "org_policy",
	"osconfig":                  "os_config",
	"oslogin":                   "os_login",
	"parametermanager":          "parameter_manager",
	"policysimulator":           "policy_simulator",
	"privateca":                 "private_ca",
	"privilegedaccessmanager":   "privileged_access_manager",
	"pubsublite":                "pubsub_lite",
	"rapidmigrationassessment":  "rapid_migration_assessment",
	"recaptchaenterprise":       "recaptcha_enterprise",
	"saasservicemgmt":           "saas_service_management",
	"sasportal":                 "sas_portal",
	"secretmanager":             "secret_manager",
	"securesourcemanager":       "secure_source_manager",
	"securitycenter":            "security_center",
	"securityposture":           "security_posture",
	"servicedirectory":          "service_directory",
	"servicemanagement":         "service_management",
	"sourcerepo":                "source_repo",
	"sqladmin":                  "sql",
	"storagebatchoperations":    "storage_batch_operations",
	"storagetransfer":           "storage_transfer",
	"toolresults":               "tool_results",
	"vmmigration":               "vm_migration",
	"vmwareengine":              "vmware_engine",
	"vpcaccess":                 "vpc_access",
	"websecurityscanner":        "web_security_scanner",
	"workflowexecutions":        "workflow",
	"workloadmanager":           "workload_manager",
}

// GoogleService is the words that a name has for the API in an address of Google,
// as in Access Context Manager.
func GoogleService(address string) string {
	host, _, _ := strings.Cut(strings.TrimPrefix(address, "//"), ".")
	if known := apis[host]; known != "" {
		host = known
	}
	words := strings.Split(host, "_")
	for i, w := range words {
		words[i] = strings.ToUpper(w[:1]) + w[1:]
	}
	return strings.Join(words, " ")
}
