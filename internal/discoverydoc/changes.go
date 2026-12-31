package discoverydoc

import (
	"cmp"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"

	uschema "github.com/ubiquex/ubx-provider-dynamic/internal/schema"
)

// Change is how an operation says what is to become of a thing.
type Change struct {
	// Mask is the parameter of the query that has the paths of what changes, or
	// the property of the body if InBody is true. "" is that there is none.
	Mask   string
	InBody bool
	// Under is the property whose own properties the paths begin with, if that
	// isn't the thing: a stored info type is changed by its config.
	Under string

	// Whole are properties that a path of the mask doesn't go into: "To update the
	// `transfer_spec` of the job, a complete transfer specification must be provided".
	Whole []string
	// With are the properties around the thing that the thing has too.
	With []string

	// Replaces is that what the body leaves out is gone. The body is then all
	// that a read shows, with the change in it.
	Replaces bool

	// Nulls is that a null takes something out at every depth, as in a JSON merge
	// patch. An API that is made of protocol buffers has no null in an object, and may
	// put what is in the body in the place of what was there: "the service must treat
	// an omitted field mask as an implied field mask equivalent to all fields that are
	// populated" (https://google.aip.dev/134). It gets objects and maps as a whole.
	Nulls bool

	// Same has the parameters of the query that make the API refuse the change if
	// the thing is no longer what a read has shown, each with the property that
	// has the value. Match is that a header does that.
	Same  map[string]string
	Match bool

	// Tags are where the body has what says which state of the thing it is about: an
	// etag, or a fingerprint. The last read has it at the same place.
	Tags [][]string

	// Says has parameters of the query that are always sent, with their values.
	Says map[string]string

	// Each is for an API that takes one thing at a time: what it can change, and
	// where a request has it.
	Each []Part
}

// Part is one thing that can be changed by itself.
type Part struct {
	As   string   // the property of the request
	Of   []string // where the thing has it
	Wrap string   // the property inside As that has the value, or "" if As has it
	// Text is that a number of the thing is a text in the request.
	Text bool
	// Always is that every request has to have it, also one for something else.
	Always bool
}

// change puts the operation that changes a thing into the document, at the path
// where it is read.
//
// A PATCH has only the change in it, so it is taken if there are both. Then the
// other one isn't in the document at all. refer is Own.Refer of the create.
func (x *translation) change(item *openapi3.PathItem, methods map[string]*rawMethod, path, last, refer string) {
	get, m := methods["get"], methods["patch"]
	if m == nil {
		m = methods["update"]
	}
	var takes *openapi3.Schema
	if m != nil && m.Request != nil && !strings.HasSuffix(m.Request.Ref, file) {
		method := "PUT"
		if m.HTTPMethod == "PATCH" {
			method = "PATCH"
		}
		op := x.operation(m, method, path)
		own := OwnOf(op)
		own.Refer = refer
		own.Change = &Change{Same: map[string]string{}, Says: map[string]string{}}
		if takes = x.changes(op, own, m, get); takes != nil {
			own.ifKnown(m, x.doc.Schemas[get.Response.Ref])
			if own.Work != nil {
				op.Responses = answers(x.ref(get.Response.Ref))
			}
			if method == "PATCH" {
				item.Patch = op
			} else if item.Put == nil {
				item.Put = op
			}
		}
	}
	OwnOf(item.Get).Apart = x.apart(methods, get, last, takes)
}

// ifKnown adds the parameters of the query that find a thing beside its ID.
func (own *Own) ifKnown(m *rawMethod, thing *rawSchema) {
	for _, q := range slices.Sorted(maps.Keys(m.Parameters)) {
		if p := m.Parameters[q]; p != nil && p.Location == "query" && own.Query[q] == "" && finds[q] && writable(thing, q) {
			own.If = append(own.If, q)
		}
	}
}

// changes fills in the body of a change, and says what it can have. nil is that
// it has nothing of the thing.
func (x *translation) changes(op *openapi3.Operation, own *Own, m, get *rawMethod) *openapi3.Schema {
	c, thing := own.Change, get.Response.Ref
	for _, q := range slices.Sorted(maps.Keys(m.Parameters)) {
		switch p := m.Parameters[q]; {
		case p == nil || p.Location != "query":
		case isMask(q):
			c.Mask = q
		case q == "updateMask.fieldPaths":
			// "If the mask is not set for an update and the document exists, any
			// existing fields will be overwritten."
			c.Replaces = true
		case q == "etag" && x.has(thing, "etag"):
			c.Same[q] = "etag"
		case q == "ifMetagenerationMatch" && x.has(thing, "metageneration"):
			c.Same[q] = "metageneration"
		case q == "mostDisruptiveAllowedAction":
			// "Compute Engine returns an error if the instance properties require a
			// more disruptive action". Nobody has approved a restart, so a change
			// that takes one is refused by the API.
			c.Says[q] = "REFRESH"
		}
	}
	c.Match = x.doc.Name == "bigquery" && x.has(thing, "etag") // its own client library sends an If-Match
	c.Replaces = c.Replaces || m.HTTPMethod == "PUT" && c.Mask == "" || replaces.MatchString(m.Description)

	op.Parameters = slices.DeleteFunc(op.Parameters, func(p *openapi3.ParameterRef) bool { return p.Value.Name == c.Mask })

	c.Nulls = merges.MatchString(m.Description) || !strings.Contains(m.Path, "{+")

	takes := x.schemas[m.Request.Ref].Value
	if is := x.doc.Schemas[m.Request.Ref]; m.Request.Ref != thing {
		for _, name := range slices.Sorted(maps.Keys(is.Properties)) {
			if p := is.Properties[name]; isMask(name) {
				c.Mask, c.InBody = name, true
				for _, whole := range complete.FindAllStringSubmatch(p.Description, -1) {
					c.Whole = append(c.Whole, camel(whole[1]))
				}
			} else if marksOf(p.Description).required && p.Type == "string" && x.has(thing, name) {
				c.With = append(c.With, name)
			} else if p.Ref == thing {
				own.In = name
			}
		}
		if each, in := x.each(m.Request.Ref, thing); len(each) > 0 {
			c.Each, own.In, c.Replaces = each, in, false
		}
		if own.In != "" {
			takes = x.schemas[thing].Value
		} else if c.InBody {
			all := *takes
			all.Properties = maps.Clone(takes.Properties)
			delete(all.Properties, c.Mask)
			for name := range all.Properties {
				c.Under = name
			}
			if takes = &all; len(all.Properties) != 1 {
				return nil
			}
		}
	}
	if not := notThese[m.ID]; not != nil {
		all := *takes
		all.Properties = maps.Clone(takes.Properties)
		for _, name := range not {
			delete(all.Properties, name)
		}
		takes = &all
	}
	if len(c.Each) == 0 && c.Under == "" {
		c.Tags = x.tags(cmp.Or(own.at(thing), m.Request.Ref), nil)
	}
	var only [][]string
	for _, one := range c.Each {
		only = append(only, one.Of)
	}
	if said := onlyThese[m.ID]; said != nil {
		for _, path := range said {
			only = append(only, strings.Split(path, "."))
		}
	}
	if only != nil {
		takes = x.only(thing, only)
	}
	op.RequestBody = body(takes.NewRef())
	return takes
}

// at is the schema of the thing if the body is around it, and otherwise "".
func (own *Own) at(thing string) string {
	if own.In != "" {
		return thing
	}
	return ""
}

// tags are the paths of the etags and the fingerprints that a request can have.
func (x *translation) tags(schema string, at []string) [][]string {
	is := x.doc.Schemas[schema]
	if is == nil || len(at) > 2 {
		return nil
	}
	var out [][]string
	for _, name := range slices.Sorted(maps.Keys(is.Properties)) {
		p, here := is.Properties[name], append(slices.Clone(at), name)
		if isTag(name) && name != "metageneration" && p.Type == "string" && !p.ReadOnly && !marksOf(p.Description).output {
			out = append(out, here)
		} else if p.Ref != "" {
			out = append(out, x.tags(p.Ref, here)...)
		}
	}
	return out
}

var complete = regexp.MustCompile("To update the `(\\w+)` of the \\w+, a complete")

func camel(name string) string {
	words := strings.Split(name, "_")
	for i, w := range words[1:] {
		words[i+1] = strings.ToUpper(w[:min(1, len(w))]) + w[min(1, len(w)):]
	}
	return strings.Join(words, "")
}

func isMask(name string) bool { return strings.HasSuffix(strings.ToLower(name), "mask") }

func (x *translation) has(schema, name string) bool {
	return x.doc.Schemas[schema] != nil && x.doc.Schemas[schema].Properties[name] != nil
}

// replaces is what a description says if a PATCH without a mask isn't one, or if
// its body has to be whole all the same: "This method overwrites the existing
// CustomerRepricingConfig", "the supplied policy will perform a full overwrite of
// all fields", "Remove the existing SynonymSet for the context and replaces it with
// a new one", "All fields must be set, even if they are not updated".
var replaces = regexp.MustCompile(`This method overwrites the existing|full overwrite of all fields|Remove the existing \w+ .* and replaces it|All fields must be set, even if they are not updated`)

// merges is what a description says if a PATCH without a mask takes a JSON merge
// patch: "This method supports PATCH semantics and uses the JSON merge patch format
// and processing rules", or only the first half of that.
var merges = regexp.MustCompile(`(?i)json\s+merge\s+patch|patch\s+semantics`)

// onlyThese are the properties that a change takes, where the description of the
// method says which ones, by the ID of the method. The schema has all of the thing,
// so a plan would promise a change that the API refuses, or leaves out without a word.
//
// Somebody read them, and Google changes its texts. TestWhatWasReadIsStillThere has
// the texts, and fails when one of them is another one.
var onlyThese = map[string][]string{
	"accesscontextmanager.accessPolicies.authorizedOrgsDescs.patch":         {"orgs"},
	"androidenterprise.users.update":                                        {"displayName"},
	"bigqueryreservation.projects.locations.capacityCommitments.patch":      {"plan", "renewalPlan"},
	"bigqueryreservation.projects.locations.reservations.assignments.patch": {"schedulingPolicy"},
	"cloudchannel.accounts.channelPartnerLinks.patch":                       {"linkState"},
	"compute.forwardingRules.patch":                                         {"networkTier"},
	"compute.globalForwardingRules.patch":                                   {"networkTier"},
	"compute.images.patch":                                                  {"family", "description", "architecture"},
	"compute.networks.patch":                                                {"routingConfig"},
	"compute.regionCommitments.update":                                      {"autoRenew", "plan"},
	"compute.storagePools.update":                                           {"poolProvisionedCapacityGb", "poolProvisionedIops", "poolProvisionedThroughput"},
	"firebaserules.projects.releases.patch":                                 {"rulesetName"},
	"healthcare.projects.locations.datasets.hl7V2Stores.messages.patch":     {"labels"},
	"iam.policies.update":                                                   {"rules", "displayName"},
	"metastore.projects.locations.services.metadataImports.patch":           {"description"},
	"ml.projects.jobs.patch":                                                {"labels"},
	"ml.projects.models.patch":                                              {"description", "defaultVersion.name"},
	"ml.projects.models.versions.patch":                                     {"description", "requestLoggingConfig", "autoScaling.minNodes", "manualScaling.nodes"},
	"privateca.projects.locations.caPools.certificates.patch":               {"labels"},
	"spanner.projects.instanceConfigs.patch":                                {"displayName", "labels"},
	"vision.projects.locations.productSets.patch":                           {"displayName"},
	"vision.projects.locations.products.patch":                              {"displayName", "description", "productLabels"},
	"vmwareengine.projects.locations.networkPeerings.patch":                 {"description"},
	"vmwareengine.projects.locations.networkPolicies.patch":                 {"internetAccess", "externalIp", "edgeServicesCidr"},
	"vmwareengine.projects.locations.privateClouds.patch":                   {"description", "encryptionConfig"},
	"vmwareengine.projects.locations.privateClouds.upgrades.patch":          {"schedule"},
	"vmwareengine.projects.locations.privateConnections.patch":              {"description", "routingMode"},
	"vmwareengine.projects.locations.vmwareEngineNetworks.patch":            {"description"},
}

// notThese are the ones that a change doesn't take, the same way: "This cannot be
// used to be update the rules in the policy."
var notThese = map[string][]string{
	"compute.securityPolicies.patch":                           {"rules"},
	"compute.regionSecurityPolicies.patch":                     {"rules"},
	"datacatalog.projects.locations.tagTemplates.patch":        {"fields"},
	"datacatalog.projects.locations.tagTemplates.fields.patch": {"type"},
	"essentialcontacts.folders.contacts.patch":                 {"email"},
	"essentialcontacts.organizations.contacts.patch":           {"email"},
	"essentialcontacts.projects.contacts.patch":                {"email"},
	"firebaseappcheck.projects.apps.debugTokens.patch":         {"token"},
}

// only is the schema of a thing with nothing in it but what is at some paths.
func (x *translation) only(schema string, paths [][]string) *openapi3.Schema {
	is, raw := x.schemas[schema].Value, x.doc.Schemas[schema]
	out := &openapi3.Schema{Type: is.Type, Properties: openapi3.Schemas{}}
	deeper := map[string][][]string{}
	for _, p := range paths {
		if q := is.Properties[p[0]]; q != nil && len(p) == 1 {
			out.Properties[p[0]] = q
		} else if q != nil {
			deeper[p[0]] = append(deeper[p[0]], p[1:])
		}
	}
	for name, in := range deeper {
		if out.Properties[name] == nil && raw.Properties[name].Ref != "" {
			out.Properties[name] = x.only(raw.Properties[name].Ref, in).NewRef()
		}
	}
	for _, name := range is.Required {
		if out.Properties[name] != nil {
			out.Required = append(out.Required, name)
		}
	}
	return out
}

// each finds what a request for GKE can change, and where the thing has that. in
// is the property of the request that is around it. "Exactly one update can be
// applied to a cluster with each request."
//
// The two have the same words for nearly everything: desiredAddonsConfig is the
// addonsConfig of the cluster, and machineType the config.machineType of a pool.
func (x *translation) each(request, thing string) (parts []Part, in string) {
	var places []string
	of := request
	switch thing {
	case "Cluster":
		if !x.has(request, "update") || !x.has(x.doc.Schemas[request].Properties["update"].Ref, "desiredLocations") {
			return nil, ""
		}
		in, of = "update", x.doc.Schemas[request].Properties["update"].Ref
		places = []string{"", "networkConfig", "nodePoolDefaults.nodeConfigDefaults", "ipAllocationPolicy"}
	case "NodePool":
		if !x.has(request, "nodeVersion") {
			return nil, ""
		}
		places = []string{"", "config"}
	default:
		return nil, ""
	}
	taken := map[string]bool{}
	names := slices.Sorted(maps.Keys(x.doc.Schemas[of].Properties))
	slices.SortStableFunc(names, func(a, b string) int { return desired(b) - desired(a) })
	for _, name := range names {
		if ofAPool[name] || name == "etag" {
			continue
		}
		p, is := x.doc.Schemas[of].Properties[name], name
		if desired(name) > 0 {
			is = strings.ToLower(name[7:8]) + name[8:]
		}
		at := places
		if known := calledOtherwise[thing+"."+name]; known != "" {
			at, is = []string{known[:strings.LastIndex("."+known, ".")]}, known[strings.LastIndex(known, ".")+1:]
			at[0] = strings.TrimSuffix(at[0], ".")
		}
		for _, place := range at {
			path := append(strings.FieldsFunc(place, func(r rune) bool { return r == '.' }), is)
			q := x.rawAt(thing, path)
			if q == nil || q.ReadOnly || marksOf(q.Description).output || taken[strings.Join(path, ".")] {
				continue
			}
			wrap, ok := x.fits(p, q)
			if !ok {
				continue
			}
			taken[strings.Join(path, ".")] = true
			parts = append(parts, Part{As: name, Of: path, Wrap: wrap, Text: p.Type == "string" && q.Type == "integer", Always: marksOf(p.Description).required})
			break
		}
	}
	return parts, in
}

func desired(name string) int {
	if strings.HasPrefix(name, "desired") && len(name) > 8 {
		return 1
	}
	return 0
}

// ofAPool are the ones in the change of a cluster that are about one of its pools,
// or that add to what is there and don't say what is to be there.
var ofAPool = map[string]bool{
	"desiredNodePoolId": true, "desiredNodeVersion": true, "desiredImageType": true, "desiredImage": true, "desiredImageProject": true, "desiredNodePoolAutoscaling": true,
	"additionalPodRangesConfig": true, "removedAdditionalPodRangesConfig": true,
	"clusterId": true, "nodePoolId": true, "projectId": true, "zone": true, "name": true,
}

// calledOtherwise has where the thing has what the request has another word for.
var calledOtherwise = map[string]string{
	"Cluster.desiredClusterAutoscaling":                    "autoscaling",
	"Cluster.desiredK8sBetaApis":                           "enableK8sBetaApis",
	"Cluster.desiredIntraNodeVisibilityConfig":             "networkConfig.enableIntraNodeVisibility",
	"Cluster.desiredL4ilbSubsettingConfig":                 "networkConfig.enableL4ilbSubsetting",
	"Cluster.desiredAdditionalIpRangesConfig":              "ipAllocationPolicy.additionalIpRangesConfigs",
	"Cluster.desiredAutopilotClusterPolicyConfig":          "autopilot.clusterPolicyConfig",
	"Cluster.desiredAutopilotWorkloadPolicyConfig":         "autopilot.workloadPolicyConfig",
	"Cluster.desiredPrivilegedAdmissionConfig":             "autopilot.privilegedAdmissionConfig",
	"Cluster.desiredEnterpriseConfig":                      "enterpriseConfig.desiredTier",
	"Cluster.desiredNodePoolLoggingConfig":                 "nodePoolDefaults.nodeConfigDefaults.loggingConfig",
	"Cluster.desiredNodePoolAutoConfigKubeletConfig":       "nodePoolAutoConfig.nodeKubeletConfig",
	"Cluster.desiredNodePoolAutoConfigLinuxNodeConfig":     "nodePoolAutoConfig.linuxNodeConfig",
	"Cluster.desiredNodePoolAutoConfigNetworkTags":         "nodePoolAutoConfig.networkTags",
	"Cluster.desiredNodePoolAutoConfigResourceManagerTags": "nodePoolAutoConfig.resourceManagerTags",
	"NodePool.image":             "config.nodeImageConfig.image",
	"NodePool.imageProject":      "config.nodeImageConfig.imageProject",
	"NodePool.nodeVersion":       "version",
	"NodePool.nodeNetworkConfig": "networkConfig",
}

func (x *translation) rawAt(schema string, path []string) *rawSchema {
	is := x.doc.Schemas[schema]
	for i, name := range path {
		if is == nil || is.Properties[name] == nil {
			return nil
		}
		if is = is.Properties[name]; i < len(path)-1 {
			is = x.doc.Schemas[is.Ref]
		}
	}
	return is
}

// fits is that a property of a request takes what the thing has, by itself or in
// an object that has nothing else.
func (x *translation) fits(takes, has *rawSchema) (wrap string, ok bool) {
	plain := func(s *rawSchema) bool { return s.Type == "string" || s.Type == "integer" }
	if takes.Ref == has.Ref && (takes.Type == has.Type || plain(takes) && plain(has)) {
		return "", true
	}
	if is := x.doc.Schemas[takes.Ref]; is != nil && len(is.Properties) == 1 {
		for name, p := range is.Properties {
			if p.Ref == has.Ref && p.Type == has.Type {
				return name, true
			}
		}
	}
	return "", false
}

// apart are the properties of a thing that the ordinary change doesn't take, and
// that the API changes with a method of its own, like the labels of an address
// with setLabels. Nobody has to make the thing again for one of them.
func (x *translation) apart(methods map[string]*rawMethod, get *rawMethod, last string, takes *openapi3.Schema) map[string]string {
	out := map[string]string{}
	thing := x.doc.Schemas[get.Response.Ref]
	if thing == nil {
		return nil
	}
	for _, called := range slices.Sorted(maps.Keys(methods)) {
		m := methods[called]
		if m == nil || m.HTTPMethod == "GET" || m.HTTPMethod == "DELETE" || called == "update" || called == "patch" {
			continue
		}
		if at, of := unnamed(pathOf(m)), unnamed(pathOf(get)); !strings.HasPrefix(at, of) || at == of {
			continue // it isn't about one thing
		}
		verb := apartVerb.FindString(called)
		if verb == "" && thing.Properties[called] == nil {
			continue
		}
		var maybe []string
		if known := apartOf[called]; known != "" {
			maybe = append(maybe, known)
		} else {
			if rest := called[len(verb):]; rest != "" {
				name := strings.ToLower(rest[:1]) + rest[1:]
				maybe = append(maybe, name, name+"s")
			}
			if m.Request != nil && x.doc.Schemas[m.Request.Ref] != nil {
				for _, name := range slices.Sorted(maps.Keys(x.doc.Schemas[m.Request.Ref].Properties)) {
					if m.Request.Ref != get.Response.Ref {
						maybe = append(maybe, name)
					}
				}
			}
		}
		for _, name := range maybe {
			if p := thing.Properties[name]; p == nil || name == "name" || name == last || isTag(name) || !writable(thing, name) && apartOf[called] == "" || takes != nil && takes.Properties[name] != nil {
				continue
			}
			if out[uschema.ToSnakeCase(name)] == "" {
				out[uschema.ToSnakeCase(name)] = called
			}
			break
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// unnamed is a path without the names of its parameters: labels are set at
// {resource} and the address is read at {address}.
func unnamed(path string) string { return parameter.ReplaceAllString(path, "{}") }

var parameter = regexp.MustCompile(`\{[^}]*\}`)

// apartVerb begins the name of a method that changes something in a thing.
var apartVerb = regexp.MustCompile(`^(set|update|modify|resize|attach|add|rename)`)

// apartOf has the ones whose name and request don't say which property it is.
var apartOf = map[string]string{
	"attachDisk":               "disks",
	"addAccessConfig":          "networkInterfaces",
	"addPeering":               "peerings",
	"addRule":                  "rules",
	"addAssociation":           "associations",
	"addInstance":              "instances",
	"addHealthCheck":           "healthChecks",
	"setBackup":                "backupPool",
	"setBackendService":        "service",
	"setSize":                  "initialNodeCount",
	"setPrivateIpGoogleAccess": "privateIpGoogleAccess",
	"setDeletionProtection":    "deletionProtection",
	"updateKmsKey":             "diskEncryptionKey",
	"modifyMembershipRoles":    "roles",
	"modifyColumnFamilies":     "columnFamilies",
}

// isTag is that a property says which state of a thing it is. Only the API sets
// it, and a change has the one of the last read in it.
func isTag(name string) bool { return tags[name] }

var tags = map[string]bool{"etag": true, "fingerprint": true, "labelFingerprint": true, "settingsVersion": true, "metageneration": true}

// tagged is the extension of a property that only the API sets, and that a change
// has in it all the same, as the last read had it.
const tagged = "x-google-tag"

// Tagged is that a schema is one for that.
func Tagged(s *openapi3.Schema) bool { return s != nil && s.Extensions[tagged] == true }
