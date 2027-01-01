package about

import (
	"strings"
	"testing"
)

func TestOf(t *testing.T) {
	for _, c := range []struct {
		name, typeName string
		texts          Texts
		want, from     string
	}{
		{"what the thing is comes first", "azure_network_thing", Texts{Thing: []string{"A multi-stage process to perform updates."}, Create: []string{"Creates a fleet of ships."}},
			"A multi-stage process to perform updates.", FromThing},
		{"what every thing of a spec begins with is left out", "aws_x_ring", Texts{Thing: []string{"Resource Type definition for AWS::X::Ring. The AWS::X::Ring resource specifies a round band of gold that people wear."}},
			"A round band of gold that people wear.", FromThing},
		{"a request isn't the thing", "github_x_secret", Texts{Create: []string{"Creates or updates a repository secret with an encrypted value."}},
			"A repository secret with an encrypted value.", FromCreate},
		{"what the create is given isn't either", "cloudflare_x_record", Texts{Create: []string{"Create a new DNS record for a zone in the specified account."}},
			"A DNS record for a zone.", FromCreate},
		{"no more than the name", "aws_sage_maker_cluster", Texts{Thing: []string{"Resource Type definition for AWS::SageMaker::Cluster"}, In: []string{"cluster"}, Service: "SageMaker"},
			"A cluster in SageMaker.", FromName},
		{"no more than the name, in other forms", "google_compute_url_map_x", Texts{Thing: []string{"Represents a UrlMapX resource."}, In: []string{"URL map x"}, Service: "Compute Engine"},
			"A URL map x in Compute Engine.", FromName},
		{"without a service the name of the type says more", "cloudflare_pipeline_sink", Texts{In: []string{"sink"}},
			"A pipeline sink in Cloudflare.", FromName},
		{"the tag", "datadog_fleet_agent", Texts{In: []string{"agent", "fleet"}, Tag: "Boats", OfTag: "Boats carry people and goods over water."},
			"A fleet agent in Datadog. Part of Boats: Boats carry people and goods over water.", FromTag},
		{"no HTML, Markdown or link", "azure_x_y", Texts{Thing: []string{"<p>A **round** `band` of [gold](https://example.com/a) &amp; silver.</p>\n\n# More\n\nSee https://example.com."}},
			"A round band of gold & silver.", FromThing},
		{"an advice isn't what it is", "google_x_y", Texts{Thing: []string{"For more information, see the docs. A round band of gold. See also that one."}},
			"A round band of gold.", FromThing},
		{"AWS's short names", "aws_x_y", Texts{Thing: []string{"Connects a LAM function with a DDB stream, which CFNlong makes."}},
			"Connects a Lambda function with a DynamoDB stream, which CloudFormation makes.", FromThing},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, from := Of(c.typeName, c.texts)
			if got != c.want || from != c.from {
				t.Errorf("got  %q (%s)\nwant %q (%s)", got, from, c.want, c.from)
			}
		})
	}
}

func TestOtherWords(t *testing.T) {
	got, from := Of("google_container_cluster", Texts{Thing: []string{"A Google Kubernetes Engine cluster."}})
	if from != FromThing || !strings.HasPrefix(got, "A Google Kubernetes Engine cluster. Also called GKE") || !strings.HasSuffix(got, " or K8s cluster.") {
		t.Errorf("got %q", got)
	}
	if got, from := Of("github_repository", Texts{Tag: "repos"}); from != FromList || !strings.HasPrefix(got, "A Git repository at GitHub. Also called ") {
		t.Errorf("got %q (%s)", got, from)
	}
}

func TestAlso(t *testing.T) {
	for want, words := range map[string][]string{
		"":                        nil,
		" Also called domain.":    {"domain"},
		" Use it to open a port.": {"to open a port"},
		" Also called a, b or c. Use it to add a domain or open a port.": {"a", "b", "c", "to add a domain", "to open a port"},
	} {
		if got := also(words); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

func TestMember(t *testing.T) {
	got := Member("google_pubsub_topic_iam_member")
	if want := "Gives one member, such as a user, a group or a service account, access to a pubsub topic with one role. " +
		"It leaves the access of others as it is. Also called grant, permission or IAM binding."; got != want {
		t.Errorf("got %q", got)
	}
}

func TestPlace(t *testing.T) {
	for address, want := range map[string]string{
		"/subscriptions/{}/resourceGroups/{}/providers/Microsoft.ContainerService/managedClusters/{}/agentPools/{}": "agent pool, managed cluster; Azure Kubernetes Service",
		"/repos/{}/{}/pulls/{}":              "pull request, repository; ",
		"/accounts/{}/pipelines/v1/sinks/{}": "sink; ",
		"//storage.googleapis.com/b/{}":      "bucket; Cloud Storage",
	} {
		in, service := Place(address)
		if got := strings.Join(in, ", ") + "; " + service; got != want {
			t.Errorf("%s: got %q, want %q", address, got, want)
		}
	}
}

// Words are for the types that people look for, and each of them stands in the
// description, so a list of everything would only make the schema bigger.
func TestWords(t *testing.T) {
	for typeName, o := range others {
		if len(o.words) > 8 {
			t.Errorf("%s has %d other words", typeName, len(o.words))
		}
		had := map[string]bool{}
		for _, w := range o.words {
			if w == "" || w != strings.TrimSpace(w) || had[w] || strings.ContainsAny(w, ".\t") {
				t.Errorf("%s: %q is empty, there twice, or no word", typeName, w)
			}
			had[w] = true
		}
		if s := o.sentence; s != "" && (!strings.HasSuffix(s, ".") || s[0] < 'A' || s[0] > 'Z') {
			t.Errorf("%s: %q isn't a sentence", typeName, s)
		}
	}
}

// Known are the types that have a line in words.
func TestKnown(t *testing.T) {
	if all := Known(); len(all) != len(others) || all[0] > all[1] {
		t.Errorf("%d types of %d, from %v", len(all), len(others), all[:2])
	}
}
