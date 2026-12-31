package settings

import (
	"cmp"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/ubiquex/ubx-provider-dynamic/internal/hosts"
)

// provider is what the table below has for each.
type provider struct {
	settings []Setting
	// parts are the {names} in an address that aren't just what a setting says.
	parts map[string]part
	// wide is for a provider with a host for each API, too many to read: what they
	// are together, as *.example.com.
	wide []string
}

// part is something in an address that comes from a setting.
type part struct {
	from string // the setting
	is   func(Values) string
	// can has everything that it can be, for what the manifest declares. If a
	// setting names a host, that is what it is without the setting.
	can []string
	// whole is that the setting names a whole address.
	whole bool
}

// The settings, as ADR 0025 has them.
var providers = map[string]provider{
	"aws": {
		settings: []Setting{
			{Name: "region", Required: true, read: region,
				Description: "The region where new resources are made, such as eu-central-1. The AWS console shows it at the top right, and `aws configure get region` prints the one of your profile."},
			{Name: "account_id", Stays: true, read: like(`^\d{12}$`, "12 digits, such as 123456789012"),
				Description: "The AWS account of this stack, 12 digits. The AWS console shows it in the menu at the top right, and `aws sts get-caller-identity` prints it as Account."},
		},
		parts: map[string]part{
			"region": {from: "region", is: func(v Values) string { return v.Get("region") }, can: []string{"*"}},
			"domain": {from: "region", is: func(v Values) string { return domain(v.Get("region")) }, can: []string{"amazonaws.com", "amazonaws.com.cn", "amazonaws.eu"}},
		},
	},
	"azure": {settings: []Setting{
		{Name: "subscription_id", Required: true, read: like(uuid, aUUID),
			Description: "The Azure subscription where new resources are made. The Azure portal lists them under Subscriptions, and `az account show` prints it as id."},
		{Name: "tenant_id", Stays: true, read: like(uuid, aUUID),
			Description: "The Microsoft Entra tenant of the subscription. The Azure portal shows it under Microsoft Entra ID, and `az account show` prints it as tenantId."},
	}},
	"google": {wide: []string{"*.googleapis.com"}, settings: []Setting{
		{Name: "project", Required: true, read: project,
			Description: "The ID of the Google Cloud project where new resources are made, such as my-project or projects/my-project. The Google Cloud console shows it in the list of projects, and `gcloud config get project` prints it."},
	}},
	"cloudflare": {settings: []Setting{
		{Name: "account_id", Required: true, read: like(`^[0-9a-f]{32}$`, "32 digits and letters from a to f"),
			Description: "The Cloudflare account where new resources are made. It is in the address of the Cloudflare dashboard, dash.cloudflare.com/<account_id>, and on the overview page of a zone under API."},
	}},
	"github": {
		settings: []Setting{
			{Name: "owner", Required: true, read: like(`^[A-Za-z0-9][A-Za-z0-9_-]*$`, "the name of an organization or a user, such as my-org"),
				Description: "The GitHub organization or user where new resources are made. It is the first part of the address of a repository, github.com/<owner>/<repository>."},
			{Name: "server", Stays: true, read: githubServer,
				Description: "The address of a GitHub Enterprise, such as github.example.com or example.ghe.com. It is what the address of its pages begins with. Without it that is github.com."},
		},
		parts: map[string]part{"server": {from: "server", whole: true, is: githubAPI, can: []string{"https://api.github.com"}}},
	},
	"kubernetes": {
		settings: []Setting{
			{Name: "server", Required: true, Stays: true, read: func(s string) (string, error) { return address(s, true) },
				Description: "The address of the API server of the cluster, such as https://10.0.0.1:6443. `kubectl config view --minify` prints it as server."},
			{Name: "namespace", read: like(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`, "small letters, digits and hyphens, and at most 63 of them"),
				Description: "The namespace where new resources are made that say none. `kubectl get namespaces` lists the ones of the cluster."},
		},
		parts: map[string]part{"server": {from: "server", whole: true, is: func(v Values) string { return v.Get("server") }}},
	},
	"datadog": {
		settings: []Setting{
			{Name: "site", Stays: true, read: site,
				Description: "The Datadog site of your organization: " + strings.Join(sites, ", ") + ". It is what the address of its pages ends with, so that https://us5.datadoghq.com is us5.datadoghq.com. Without it that is datadoghq.com."},
		},
		parts: map[string]part{"site": {from: "site", is: func(v Values) string { return cmp.Or(v.Get("site"), sites[0]) }, can: sites}},
	},
	"digitalocean": {settings: []Setting{
		{Name: "team_uuid", Stays: true, read: like(`^[0-9a-fA-F]{8}[0-9a-fA-F-]{24,32}$`, "an ID of digits and letters from a to f"),
			Description: "The ID of the DigitalOcean team of this stack. `doctl account get --output json` prints it as team.uuid."},
	}},
}

const (
	uuid  = `^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`
	aUUID = "an ID such as 00000000-0000-0000-0000-000000000000"
)

// like is a setting that has to look like something. how says that to a person.
func like(pattern, how string) func(string) (string, error) {
	re := regexp.MustCompile(pattern)
	return func(s string) (string, error) {
		if !re.MatchString(s) {
			return "", fmt.Errorf("%q: it has to be %s", s, how)
		}
		return s, nil
	}
}

// The regions of AWS and the domains of their addresses are the ones of its SDK:
// aws-sdk-go-v2/internal/endpoints/awsrulesfn/partitions.json. GovCloud has the
// same domain as the others, and China and the European Sovereign Cloud don't. The
// ones for secret services aren't here.
var domains = []struct {
	region *regexp.Regexp
	domain string
}{
	{regexp.MustCompile(`^(us|eu|ap|sa|ca|me|af|il|mx)-[a-z]+-\d$`), "amazonaws.com"},
	{regexp.MustCompile(`^us-gov-[a-z]+-\d$`), "amazonaws.com"},
	{regexp.MustCompile(`^cn-[a-z]+-\d$`), "amazonaws.com.cn"},
	{regexp.MustCompile(`^eusc-de-[a-z]+-\d$`), "amazonaws.eu"},
}

func domain(region string) string {
	for _, d := range domains {
		if d.region.MatchString(region) {
			return d.domain
		}
	}
	return ""
}

func region(s string) (string, error) {
	if domain(s) == "" {
		return "", fmt.Errorf("%q: it has to be a region of AWS, such as eu-central-1, us-gov-west-1 or cn-north-1", s)
	}
	return s, nil
}

var projectID = regexp.MustCompile(`^([a-z0-9][a-z0-9.-]*:)?[a-z0-9][a-z0-9-]*[a-z0-9]$`)

// project takes both ways in which Google writes it.
func project(s string) (string, error) {
	id := strings.TrimPrefix(s, "projects/")
	if !projectID.MatchString(id) {
		return "", fmt.Errorf("%q: it has to be the ID of a project, such as my-project", s)
	}
	return id, nil
}

// sites are the ones in the specs of Datadog. There a site can also be any name.
// Here it can't, because the keys would go to whoever has the one with the typo.
var sites = []string{"datadoghq.com", "us3.datadoghq.com", "us5.datadoghq.com", "ap1.datadoghq.com", "ap2.datadoghq.com", "uk1.datadoghq.com", "datadoghq.eu", "ddog-gov.com", "us2.ddog-gov.com"}

// DatadogAPIs are the hosts of the API of Datadog, one for each site.
func DatadogAPIs() []string {
	var out []string
	for _, s := range sites {
		out = append(out, "api."+s)
	}
	return out
}

func site(s string) (string, error) {
	if !slices.Contains(sites, s) {
		return "", fmt.Errorf("%q: it has to be one of %s", s, strings.Join(sites, ", "))
	}
	return s, nil
}

// githubServer takes the address of the pages, with or without https://.
func githubServer(s string) (string, error) {
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	return address(s, false)
}

// githubAPI is where the API of a GitHub is. For GitHub Enterprise that depends on
// who runs it:
// https://docs.github.com/en/enterprise-server/rest/using-the-rest-api/getting-started-with-the-rest-api
// https://docs.github.com/en/enterprise-cloud@latest/admin/data-residency/network-details-for-ghecom
func githubAPI(v Values) string {
	server := cmp.Or(v.Get("server"), "https://github.com")
	u, err := url.Parse(server)
	switch {
	case err != nil:
		return ""
	case u.Host == "github.com" || u.Host == "www.github.com":
		return "https://api.github.com"
	case strings.HasSuffix(u.Host, ".ghe.com"):
		return "https://api." + strings.TrimPrefix(u.Host, "api.")
	}
	return server + "/api/v3"
}

var hostname = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)*$`)

// address takes the address of a server: https, a host, a port if it has one, and
// a path if it can have one.
func address(s string, path bool) (string, error) {
	u, err := url.Parse(s)
	if err != nil {
		return "", errors.New("read: it has to be an address such as https://example.com")
	}
	host := strings.ToLower(u.Hostname())
	_, notIP := netip.ParseAddr(host)
	switch {
	case u.Scheme != "https" && (u.Scheme != "http" || !hosts.Local(host)):
		return "", fmt.Errorf("%q: it has to begin with https://", s)
	case notIP != nil && !hostname.MatchString(host):
		return "", fmt.Errorf("%q: that isn't the name of a host", s)
	case u.User != nil:
		return "", errors.New("one with a login in it. It is in the ledger, and everybody who reads that would see it")
	case u.RawQuery != "" || u.Fragment != "" || u.ForceQuery || strings.ContainsAny(u.Path, "{}%") || strings.Contains(u.Path, ".."):
		return "", fmt.Errorf("%q: it has to end after the host or its path", s)
	case !path && strings.Trim(u.Path, "/") != "":
		return "", fmt.Errorf("%q: it has to end after the host", s)
	}
	u.Host = strings.ToLower(u.Host)
	u.Path = strings.TrimRight(u.Path, "/")
	return u.String(), nil
}
