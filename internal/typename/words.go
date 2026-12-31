package typename

import (
	"strings"
	"unicode"
)

// split takes the words of a name apart: publicIPAddresses, public-ip-addresses
// and public_ip_addresses are the same three.
func split(s string) []string {
	var words []string
	var word []rune
	end := func() {
		if len(word) > 0 {
			words = append(words, strings.ToLower(string(word)))
			word = nil
		}
	}
	in := []rune(cased.Replace(s))
	for i, r := range in {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			end()
			continue
		}
		if unicode.IsUpper(r) && i > 0 {
			after := i+1 < len(in) && unicode.IsLower(in[i+1])
			if after && in[i+1] == 's' && (i+2 == len(in) || !unicode.IsLower(in[i+2])) {
				after = false // the plural of an abbreviation, as in publicIPs
			}
			if before := in[i-1]; unicode.IsLower(before) || unicode.IsDigit(before) || unicode.IsUpper(before) && after {
				end()
			}
		}
		word = append(word, r)
	}
	end()
	var out []string
	for _, w := range words {
		if known := compound[w]; known != "" {
			out = append(out, strings.Split(known, "_")...)
		} else {
			out = append(out, w)
		}
	}
	return out
}

// compound has the words that a spec writes together, or takes apart where
// nobody else does.
var compound = map[string]string{
	"adfcdc":                 "change_data_capture",
	"adfcdcs":                "change_data_captures",
	"aigateway":              "ai_gateway",
	"aigateways":             "ai_gateways",
	"apicategories":          "api_categories",
	"apidocs":                "api_docs",
	"apiproducts":            "api_products",
	"appgroups":              "app_groups",
	"artifactsources":        "artifact_sources",
	"attachednetworks":       "attached_networks",
	"cloudngfw":              "cloud_ngfw",
	"consumergroups":         "consumer_groups",
	"customimages":           "custom_images",
	"datacollectors":         "data_collectors",
	"dataflows":              "data_flows",
	"devboxdefinitions":      "dev_box_definitions",
	"devcenters":             "dev_centers",
	"dicomservices":          "dicom_services",
	"eventhubs":              "event_hubs",
	"featuresets":            "feature_sets",
	"featurestore":           "feature_store",
	"featurestoreentities":   "feature_store_entities",
	"fhirdestinations":       "fhir_destinations",
	"fhirservices":           "fhir_services",
	"firewallpolicies":       "firewall_policies",
	"fleetspace":             "fleet_space",
	"p2svpn":                 "p2s_vpn",
	"fleetspaces":            "fleet_spaces",
	"fqdnlists":              "fqdn_lists",
	"hybridconnection":       "hybrid_connection",
	"iotconnectors":          "iot_connectors",
	"keyvaluemaps":           "key_value_maps",
	"linkedservices":         "linked_services",
	"notificationchannels":   "notification_channels",
	"pagerules":              "page_rules",
	"policysets":             "policy_sets",
	"premieraddons":          "premier_addons",
	"prefixlists":            "prefix_lists",
	"raitopics":              "rai_topics",
	"rateplans":              "rate_plans",
	"resourcefiles":          "resource_files",
	"resourcegroups":         "resource_groups",
	"schemagroups":           "schema_groups",
	"serverfarms":            "server_farms",
	"servicefabrics":         "service_fabrics",
	"servicerunners":         "service_runners",
	"sitecontainers":         "site_containers",
	"siteextensions":         "site_extensions",
	"sourcecontrols":         "source_controls",
	"statuspages":            "status_pages",
	"streamingjobs":          "streaming_jobs",
	"targetservers":          "target_servers",
	"trafficmanagerprofiles": "traffic_manager_profiles",
	"virtualendpoints":       "virtual_endpoints",
	"virtualmachines":        "virtual_machines",
	"virtualnetworks":        "virtual_networks",
	"webtests":               "web_tests",
	"zerotrust":              "zero_trust",
	"addsservices":           "adds_services",
	"authenticationsettings": "authentication_settings",
	"autoscalesettings":      "autoscale_settings",
	"discoveryrules":         "discovery_rules",
	"environmentsettings":    "environment_settings",
	"exportconfiguration":    "export_configuration",
	"galleryimages":          "gallery_images",
	"healthmodels":           "health_models",
	"hypervcollectors":       "hyperv_collectors",
	"importcollectors":       "import_collectors",
	"labaccounts":            "lab_accounts",
	"servercollectors":       "server_collectors",
	"groupsv2":               "group_v2",
	"servicemembers":         "service_members",
	"signaldefinitions":      "signal_definitions",
	"sqlcollectors":          "sql_collectors",
	"vmwarecollectors":       "vmware_collectors",
	"volumegroups":           "volume_groups",
	"webappcollectors":       "web_app_collectors",
	"workbooktemplates":      "workbook_templates",
}

// cased has the names whose capitals say nothing about where a word begins.
var cased = strings.NewReplacer(
	"DBfor", "DbFor", "PostgreSQL", "Postgresql", "MySQL", "Mysql",
	"HDInsight", "Hdinsight", "IoT", "Iot", "SignalR", "Signalr",
	"ScVmm", "Scvmm", "replicationvCenter", "replicationVcenter",
	"OpenShift", "Openshift", "openShift", "openshift", "signalR", "signalr", "VCore", "Vcore",
	"VMwarevSphere", "VmwareVsphere", "VMware", "Vmware", "GitHub", "Github", "SaaS", "Saas", "MongoDB", "Mongodb", "PowerShell", "Powershell",
	"CSIDriver", "CsiDriver", "CSINode", "CsiNode", "CSIStorage", "CsiStorage",
)

// asIs has the words that end like a plural and aren't one, and the names of
// products that are.
var asIs = map[string]bool{
	"analytics": true, "aws": true, "cws": true, "dls": true, "dns": true,
	"insights": true, "kubernetes": true, "nfs": true,
	"obs": true, "saas": true, "sas": true, "series": true, "sms": true,
	"tls": true,
}

// irregular has the words whose singular the endings below get wrong.
var irregular = map[string]string{
	"aliases": "alias", "analyses": "analysis", "apis": "api", "bookshelves": "bookshelf", "caches": "cache", "cnis": "cni", "corpora": "corpus", "gpus": "gpu",
}

// one is a word in the singular.
func one(w string) string {
	if known := irregular[w]; known != "" {
		return known
	}
	switch {
	case asIs[w] || !strings.HasSuffix(w, "s") || strings.HasSuffix(w, "ss") || strings.HasSuffix(w, "us") || strings.HasSuffix(w, "is"):
		return w
	case strings.HasSuffix(w, "ies") && len(w) > 4:
		return strings.TrimSuffix(w, "ies") + "y"
	}
	for _, end := range []string{"sses", "xes", "ches", "shes", "uses"} {
		if strings.HasSuffix(w, end) {
			return strings.TrimSuffix(w, "es")
		}
	}
	return strings.TrimSuffix(w, "s")
}

// singular is a name with its last word in the singular.
func singular(words []string) []string {
	if len(words) == 0 {
		return words
	}
	last := len(words) - 1
	if last > 0 && words[last-1] == "ms" && words[last] == "teams" {
		return words // the product of Microsoft
	}
	return append(words[:last:last], one(words[last]))
}

// join puts next behind words. What words ends with and next begins with is
// there once, whatever its number: storage and storage_accounts are
// storage_account.
func join(words, next []string) []string {
	for n := min(len(words), len(next)); n > 0; n-- {
		same := true
		for i, w := range words[len(words)-n:] {
			same = same && one(w) == one(next[i])
		}
		if same {
			return append(words[:len(words)-n:len(words)-n], next...)
		}
	}
	return append(words[:len(words):len(words)], next...)
}

// Words are the words of a segment of an address, the last one in the singular.
func Words(segment string) []string { return singular(split(segment)) }
