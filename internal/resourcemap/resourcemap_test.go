package resourcemap

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
)

// buildGitHubShapedDoc mirrors the real structural quirk this package was
// built to handle: repositories are READ at /repos/{owner}/{repo} but
// CREATED at /orgs/{org}/repos -- two entirely different path prefixes,
// connected only by both returning the same "repository" component schema.
func buildGitHubShapedDoc() *openapi3.T {
	repoSchema := openapi3.NewObjectSchema().
		WithProperty("id", openapi3.NewIntegerSchema()).
		WithProperty("name", openapi3.NewStringSchema())
	repoSchema.Required = []string{"name"}
	repoSchemaRef := openapi3.NewSchemaRef("#/components/schemas/repository", repoSchema)

	readOp := &openapi3.Operation{
		OperationID: "repos/get",
		Responses:   responses200(repoSchemaRef),
	}
	updateOp := &openapi3.Operation{
		OperationID: "repos/update",
		Responses:   responses200(repoSchemaRef),
	}
	deleteOp := &openapi3.Operation{
		OperationID: "repos/delete",
		Responses:   openapi3.NewResponses(),
	}
	createOp := &openapi3.Operation{
		OperationID: "repos/create-in-org",
		Responses:   responses201(repoSchemaRef),
	}

	doc := &openapi3.T{OpenAPI: "3.0.3", Info: &openapi3.Info{Title: "t", Version: "1"}}
	doc.Paths = openapi3.NewPaths(
		openapi3.WithPath("/repos/{owner}/{repo}", &openapi3.PathItem{
			Get: readOp, Patch: updateOp, Delete: deleteOp,
		}),
		openapi3.WithPath("/orgs/{org}/repos", &openapi3.PathItem{
			Post: createOp,
		}),
		// A trailing-param item path (a real read candidate) with no
		// matching create operation anywhere in the document -- must be
		// skipped, not turned into a broken resource.
		openapi3.WithPath("/orgs/{org}", &openapi3.PathItem{
			Get: &openapi3.Operation{
				OperationID: "orgs/get",
				Responses:   responses200(openapi3.NewSchemaRef("#/components/schemas/organization-full", openapi3.NewObjectSchema().WithProperty("login", openapi3.NewStringSchema()))),
			},
		}),
	)
	return doc
}

func responses200(schema *openapi3.SchemaRef) *openapi3.Responses {
	r := openapi3.NewResponses()
	desc := "ok"
	r.Set("200", &openapi3.ResponseRef{Value: &openapi3.Response{
		Description: &desc,
		Content:     openapi3.Content{"application/json": openapi3.NewMediaType().WithSchemaRef(schema)},
	}})
	return r
}

func responses201(schema *openapi3.SchemaRef) *openapi3.Responses {
	r := openapi3.NewResponses()
	desc := "created"
	r.Set("201", &openapi3.ResponseRef{Value: &openapi3.Response{
		Description: &desc,
		Content:     openapi3.Content{"application/json": openapi3.NewMediaType().WithSchemaRef(schema)},
	}})
	return r
}

func TestDiscover_GitHubShapedCreatePathDiffersFromReadPath(t *testing.T) {
	doc := buildGitHubShapedDoc()
	resources, notes, err := Discover(doc, "github")
	if err != nil {
		t.Fatal(err)
	}
	if len(resources) != 1 {
		t.Fatalf("expected exactly one resource, got %d: %+v", len(resources), resources)
	}
	r := resources[0]
	if r.TypeName != "github_repository" {
		t.Fatalf("expected github_repository, got %q", r.TypeName)
	}
	if r.ReadPath != "/repos/{owner}/{repo}" {
		t.Fatalf("unexpected read path: %s", r.ReadPath)
	}
	if r.CreatePath != "/orgs/{org}/repos" || r.CreateMethod != "POST" {
		t.Fatalf("unexpected create: %s %s", r.CreateMethod, r.CreatePath)
	}
	if r.UpdateMethod != "PATCH" {
		t.Fatalf("expected PATCH update, got %q", r.UpdateMethod)
	}
	if r.DeleteOperation == nil {
		t.Fatal("expected a delete operation")
	}
	if got := r.PathParams; len(got) != 2 || got[0] != "owner" || got[1] != "repo" {
		t.Fatalf("unexpected path params: %v", got)
	}

	foundSkipNote := false
	for _, n := range notes {
		if n.Path == "/orgs/{org}" {
			foundSkipNote = true
		}
	}
	if !foundSkipNote {
		t.Fatalf("expected a note explaining /orgs/{org} was skipped (no matching create), got %+v", notes)
	}
}

func TestDiscover_NoPaths(t *testing.T) {
	doc := &openapi3.T{OpenAPI: "3.0.3", Info: &openapi3.Info{Title: "t", Version: "1"}}
	if _, _, err := Discover(doc, "x"); err == nil {
		t.Fatal("expected error for nil Paths")
	}
}

// TestSplitQualifiedRefName_RealKubernetesShapes proves the real, dotted,
// package-qualified ref-name split against the exact real shapes confirmed
// live against Kubernetes' own real, converted-from-Swagger2 spec this
// session (the onboarding-pipeline naming work) -- both the common
// "io.k8s.api.<group>.<version>.<Kind>" family and the real, structurally
// different "io.k8s.<component>.pkg.apis.<group>.<version>.<Kind>" family
// (apiextensions-apiserver's own CustomResourceDefinition), proving the
// "last 3 segments, middle one a real version token" heuristic generalizes
// across both without hardcoding either real prefix depth.
// buildARMShapedDoc mirrors Azure's own real ARM convention, confirmed
// live against the real Microsoft.Compute spec: a resource is created via
// PUT on the EXACT SAME item path as its own GET, not POST-to-a-collection
// the way GitHub's own convention works -- no POST operation anywhere in
// the document at all.
func buildARMShapedDoc() *openapi3.T {
	vmSchema := openapi3.NewObjectSchema().
		WithProperty("id", openapi3.NewStringSchema()).
		WithProperty("name", openapi3.NewStringSchema())
	vmSchemaRef := openapi3.NewSchemaRef("#/components/schemas/VirtualMachine", vmSchema)

	readOp := &openapi3.Operation{OperationID: "vm/get", Responses: responses200(vmSchemaRef)}
	putOp := &openapi3.Operation{OperationID: "vm/createOrUpdate", Responses: responses200(vmSchemaRef)}
	deleteOp := &openapi3.Operation{OperationID: "vm/delete", Responses: openapi3.NewResponses()}

	doc := &openapi3.T{OpenAPI: "3.0.3", Info: &openapi3.Info{Title: "t", Version: "1"}}
	doc.Paths = openapi3.NewPaths(
		openapi3.WithPath("/subscriptions/{subscriptionId}/resourceGroups/{rg}/virtualMachines/{vmName}", &openapi3.PathItem{
			Get: readOp, Put: putOp, Delete: deleteOp,
		}),
	)
	return doc
}

func TestDiscover_ARMShapedCreateIsPUTOnTheSameItemPath(t *testing.T) {
	doc := buildARMShapedDoc()
	resources, _, err := Discover(doc, "azure")
	if err != nil {
		t.Fatal(err)
	}
	if len(resources) != 1 {
		t.Fatalf("expected exactly one resource (a real, generic PUT-only create/update convention -- ARM is not the only API that creates with PUT), got %d: %+v", len(resources), resources)
	}
	r := resources[0]
	const itemPath = "/subscriptions/{subscriptionId}/resourceGroups/{rg}/virtualMachines/{vmName}"
	if r.CreateMethod != "PUT" || r.CreatePath != itemPath {
		t.Fatalf("expected create via PUT on the item path itself, got %s %s", r.CreateMethod, r.CreatePath)
	}
	// The identical real PUT operation ALSO serves as this resource's own
	// update (ARM's real idempotent-upsert semantics: PUT creates if
	// absent, replaces if present) -- both the rule in create.go and findSibling
	// independently arriving at the same real operation is correct, not
	// a bug to reconcile away.
	if r.UpdateMethod != "PUT" {
		t.Fatalf("expected PUT update (the same real upsert operation), got %q", r.UpdateMethod)
	}
	if r.DeleteOperation == nil {
		t.Fatal("expected a delete operation")
	}
}

// TestDiscover_UBI181Allowlist_NeverCrossesIntoASiblingSubResource is the
// real, confirmed misattribution case that first shipped broken: a
// "create"-named operation living on a DEEPER, differently-parameterized
// path than its own read candidate (a genuine, separate nested resource
// -- Azure's own real SqlPoolSensitivityLabels_CreateOrUpdate, nested
// two segments and a new path parameter below its own column) must
// never be attributed to the shallower candidate.
func TestDiscover_UBI181Allowlist_NeverCrossesIntoASiblingSubResource(t *testing.T) {
	columnSchema := openapi3.NewObjectSchema().WithProperty("name", openapi3.NewStringSchema())
	columnRef := openapi3.NewSchemaRef("#/components/schemas/DatabaseColumn", columnSchema)
	labelSchema := openapi3.NewObjectSchema().WithProperty("labelName", openapi3.NewStringSchema())
	labelRef := openapi3.NewSchemaRef("#/components/schemas/SensitivityLabel", labelSchema)

	readOp := &openapi3.Operation{OperationID: "columns/get", Responses: responses200(columnRef)}
	createLabelOp := &openapi3.Operation{OperationID: "SqlPoolSensitivityLabels_CreateOrUpdate", Responses: responses200(labelRef)}

	doc := &openapi3.T{OpenAPI: "3.0.3", Info: &openapi3.Info{Title: "t", Version: "1"}}
	doc.Paths = openapi3.NewPaths(
		openapi3.WithPath("/databases/{databaseName}/columns/{columnName}", &openapi3.PathItem{Get: readOp}),
		openapi3.WithPath("/databases/{databaseName}/columns/{columnName}/sensitivityLabels/{labelSource}", &openapi3.PathItem{Put: createLabelOp}),
	)

	resources, notes, err := Discover(doc, "azure")
	if err != nil {
		t.Fatal(err)
	}
	if len(resources) != 0 {
		t.Fatalf("expected zero resources -- the sibling sub-resource's create must never attribute to the shallower column candidate, got %+v", resources)
	}
	foundSkipNote := false
	for _, n := range notes {
		if n.Path == "/databases/{databaseName}/columns/{columnName}" {
			foundSkipNote = true
		}
	}
	if !foundSkipNote {
		t.Fatalf("expected a skip note for the column candidate, got %+v", notes)
	}
}

// TestFindCreate_PrefersPOSTOverPUTWhenBothMatch confirms that the rule favors a real
// POST-to-collection create endpoint over an item-path PUT when a
// provider's own real spec offers both for the same resource shape (a
// real, common combination: create via POST, full-replace via PUT) --
// the PUT-as-create widening must never regress a provider that already
// works correctly via POST (GitHub/Kubernetes/Datadog).
func TestFindCreate_PrefersPOSTOverPUTWhenBothMatch(t *testing.T) {
	widgetSchema := openapi3.NewObjectSchema().WithProperty("id", openapi3.NewStringSchema())
	widgetRef := openapi3.NewSchemaRef("#/components/schemas/Widget", widgetSchema)

	readOp := &openapi3.Operation{OperationID: "widget/get", Responses: responses200(widgetRef)}
	postOp := &openapi3.Operation{OperationID: "widget/create", Responses: responses201(widgetRef)}
	putOp := &openapi3.Operation{OperationID: "widget/replace", Responses: responses200(widgetRef)}

	doc := &openapi3.T{OpenAPI: "3.0.3", Info: &openapi3.Info{Title: "t", Version: "1"}}
	doc.Paths = openapi3.NewPaths(
		openapi3.WithPath("/widgets/{id}", &openapi3.PathItem{Get: readOp, Put: putOp}),
		openapi3.WithPath("/widgets", &openapi3.PathItem{Post: postOp}),
	)

	resources, _, err := Discover(doc, "acme")
	if err != nil {
		t.Fatal(err)
	}
	if len(resources) != 1 {
		t.Fatalf("expected exactly one resource, got %d: %+v", len(resources), resources)
	}
	if r := resources[0]; r.CreateMethod != "POST" || r.CreatePath != "/widgets" {
		t.Fatalf("expected the real POST-to-collection endpoint to win over the item-path PUT, got %s %s", r.CreateMethod, r.CreatePath)
	}
}

func TestSplitQualifiedRefName_RealKubernetesShapes(t *testing.T) {
	cases := []struct {
		ref, wantService, wantVersion, wantNoun string
	}{
		{"io.k8s.api.apps.v1.Deployment", "apps", "v1", "Deployment"},
		{"io.k8s.api.core.v1.Pod", "core", "v1", "Pod"},
		{"io.k8s.api.admissionregistration.v1alpha1.MutatingAdmissionPolicy", "admissionregistration", "v1alpha1", "MutatingAdmissionPolicy"},
		{"io.k8s.apiextensions-apiserver.pkg.apis.apiextensions.v1.CustomResourceDefinition", "apiextensions", "v1", "CustomResourceDefinition"},
	}
	for _, c := range cases {
		service, version, noun, ok := splitQualifiedRefName(c.ref)
		if !ok {
			t.Errorf("splitQualifiedRefName(%q): ok = false, want true", c.ref)
			continue
		}
		if service != c.wantService || version != c.wantVersion || noun != c.wantNoun {
			t.Errorf("splitQualifiedRefName(%q) = (%q, %q, %q), want (%q, %q, %q)", c.ref, service, version, noun, c.wantService, c.wantVersion, c.wantNoun)
		}
	}
}

// TestSplitQualifiedRefName_NonQualifiedNamesUnaffected proves GitHub's/
// Datadog's own real, flatter, single-concept ref names (no version-like
// segment anywhere) correctly report ok=false -- deriveNoun's own existing,
// unchanged single-noun fallback applies, not a false-positive split.
func TestSplitQualifiedRefName_NonQualifiedNamesUnaffected(t *testing.T) {
	for _, ref := range []string{"full-repository", "gist-simple", "Widget", "a.b"} {
		if _, _, _, ok := splitQualifiedRefName(ref); ok {
			t.Errorf("splitQualifiedRefName(%q): ok = true, want false (no real version-shaped segment present)", ref)
		}
	}
}

// kind is how Kubernetes' spec says what an operation is about.
func kind(group, version, name string) map[string]any {
	return map[string]any{"x-kubernetes-group-version-kind": map[string]any{"group": group, "version": version, "kind": name}}
}

// TestDiscover_VersionCollisionRecoveredNotDropped is UBI-176's own real
// regression test: a stable v1 and a beta v1beta1 sibling of the same real
// Kind (identical response schema shape, e.g. Kubernetes'
// io.k8s.api.apps.v1.Deployment / io.k8s.api.apps.v1beta1.Deployment) used
// to collide on an identical, version-stripped typeName -- seenTypeNames'
// own collision guard then silently kept whichever sorted first by
// ReadPath and dropped the other, no matter which version was actually
// current. Both must now survive: the path-sort winner keeps its own
// plain, unversioned name unchanged (a real, deliberate backward-
// compatibility constraint -- no already-published typeName may move),
// the loser gets a version-qualified name instead of being dropped.
func TestDiscover_VersionCollisionRecoveredNotDropped(t *testing.T) {
	schemaRefFor := func(refName string) *openapi3.SchemaRef {
		return openapi3.NewSchemaRef("#/components/schemas/"+refName, openapi3.NewObjectSchema())
	}

	stableSchemaRef := schemaRefFor("io.k8s.api.apps.v1.Deployment")
	betaSchemaRef := schemaRefFor("io.k8s.api.apps.v1beta1.Deployment")

	stableRead := &openapi3.Operation{Extensions: kind("apps", "v1", "Deployment"), OperationID: "apps-v1/read", Responses: responses200(stableSchemaRef)}
	stableCreate := &openapi3.Operation{OperationID: "apps-v1/create", Responses: responses201(stableSchemaRef)}
	betaRead := &openapi3.Operation{Extensions: kind("apps", "v1beta1", "Deployment"), OperationID: "apps-v1beta1/read", Responses: responses200(betaSchemaRef)}
	betaCreate := &openapi3.Operation{OperationID: "apps-v1beta1/create", Responses: responses201(betaSchemaRef)}

	doc := &openapi3.T{OpenAPI: "3.0.3", Info: &openapi3.Info{Title: "t", Version: "1"}}
	doc.Paths = openapi3.NewPaths(
		openapi3.WithPath("/apis/apps/v1/namespaces/{namespace}/deployments/{name}", &openapi3.PathItem{Get: stableRead}),
		openapi3.WithPath("/apis/apps/v1/namespaces/{namespace}/deployments", &openapi3.PathItem{Post: stableCreate}),
		openapi3.WithPath("/apis/apps/v1beta1/namespaces/{namespace}/deployments/{name}", &openapi3.PathItem{Get: betaRead}),
		openapi3.WithPath("/apis/apps/v1beta1/namespaces/{namespace}/deployments", &openapi3.PathItem{Post: betaCreate}),
	)

	resources, notes, err := Discover(doc, "kubernetes")
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range notes {
		if strings.Contains(n.Detail, "skipped rather than disambiguated") {
			t.Errorf("expected no drop notes, got: %s: %s", n.Path, n.Detail)
		}
	}
	if len(resources) != 2 {
		t.Fatalf("expected both the v1 and v1beta1 Deployment to survive, got %d: %+v", len(resources), resources)
	}
	byType := map[string]Resource{}
	for _, r := range resources {
		byType[r.TypeName] = r
	}
	if _, ok := byType["kubernetes_apps_deployment"]; !ok {
		t.Errorf("expected the path-sort winner to keep the plain, unversioned name kubernetes_apps_deployment, got types: %v", keysOf(byType))
	}
	if _, ok := byType["kubernetes_apps_v1beta1_deployment"]; !ok {
		t.Errorf("expected the recovered sibling to get the version-qualified name kubernetes_apps_v1beta1_deployment, got types: %v", keysOf(byType))
	}
}

// TestDiscover_HigherMajorVersionWinsThePlainNameOverPathSortOrder is
// UBI-176's own real, live-found refinement: ReadPath's own lexicographic
// sort order is NOT the same thing as real API version priority --
// "v1" < "v2" as strings, so a naive path-sort-wins rule would let an
// OLDER, superseded major version (autoscaling/v1) keep the plain name
// over the real, current, preferred one (autoscaling/v2), even though
// neither is a prerelease. Confirmed live against the real
// autoscaling/v2 vs v1 HorizontalPodAutoscaler case (v2 replaces v1's
// own single CPU-utilization target with a real multi-metric array) and
// the real per-API-group "preferredVersion" signal Kubernetes itself
// publishes (api/discovery/apis__autoscaling.json, same repo, same
// release tag as the OpenAPI spec, confirming v2) -- this package
// computes the identical, real, standard version-priority order
// locally (versionPriority) rather than requiring a second live fetch.
func TestDiscover_HigherMajorVersionWinsThePlainNameOverPathSortOrder(t *testing.T) {
	schemaRefFor := func(refName string) *openapi3.SchemaRef {
		return openapi3.NewSchemaRef("#/components/schemas/"+refName, openapi3.NewObjectSchema())
	}
	v1Ref := schemaRefFor("io.k8s.api.autoscaling.v1.HorizontalPodAutoscaler")
	v2Ref := schemaRefFor("io.k8s.api.autoscaling.v2.HorizontalPodAutoscaler")

	v1Read := &openapi3.Operation{Extensions: kind("autoscaling", "v1", "HorizontalPodAutoscaler"), OperationID: "hpa-v1/read", Responses: responses200(v1Ref)}
	v1Create := &openapi3.Operation{OperationID: "hpa-v1/create", Responses: responses201(v1Ref)}
	v2Read := &openapi3.Operation{Extensions: kind("autoscaling", "v2", "HorizontalPodAutoscaler"), OperationID: "hpa-v2/read", Responses: responses200(v2Ref)}
	v2Create := &openapi3.Operation{OperationID: "hpa-v2/create", Responses: responses201(v2Ref)}

	doc := &openapi3.T{OpenAPI: "3.0.3", Info: &openapi3.Info{Title: "t", Version: "1"}}
	// v1's own paths are declared FIRST and sort lexicographically ahead
	// of v2's -- exactly the real shape that used to make v1 win purely
	// by path order, the bug this test locks in the fix for.
	doc.Paths = openapi3.NewPaths(
		openapi3.WithPath("/apis/autoscaling/v1/namespaces/{namespace}/horizontalpodautoscalers/{name}", &openapi3.PathItem{Get: v1Read}),
		openapi3.WithPath("/apis/autoscaling/v1/namespaces/{namespace}/horizontalpodautoscalers", &openapi3.PathItem{Post: v1Create}),
		openapi3.WithPath("/apis/autoscaling/v2/namespaces/{namespace}/horizontalpodautoscalers/{name}", &openapi3.PathItem{Get: v2Read}),
		openapi3.WithPath("/apis/autoscaling/v2/namespaces/{namespace}/horizontalpodautoscalers", &openapi3.PathItem{Post: v2Create}),
	)

	resources, _, err := Discover(doc, "kubernetes")
	if err != nil {
		t.Fatal(err)
	}
	byType := map[string]Resource{}
	for _, r := range resources {
		byType[r.TypeName] = r
	}
	if r, ok := byType["kubernetes_autoscaling_horizontal_pod_autoscaler"]; !ok {
		t.Fatalf("expected the plain, unversioned name to exist, got types: %v", keysOf(byType))
	} else if !strings.Contains(r.ReadPath, "/v2/") {
		t.Errorf("expected the plain name to belong to v2 (the real, current, preferred version), got ReadPath %q", r.ReadPath)
	}
	if _, ok := byType["kubernetes_autoscaling_v1_horizontal_pod_autoscaler"]; !ok {
		t.Errorf("expected the recovered older-major sibling to get the version-qualified name kubernetes_autoscaling_v1_horizontal_pod_autoscaler, got types: %v", keysOf(byType))
	}
}

func TestVersionPriority_RealKubernetesOrdering(t *testing.T) {
	// Each row must outrank every row after it -- the real, standard
	// Kubernetes API version-priority order: GA beats any prerelease
	// regardless of number, beta beats alpha, higher number wins within
	// a tier.
	inOrder := []string{"v10", "v2", "v1", "v11beta2", "v10beta3", "v3beta1", "v12alpha1", "v11alpha2", "v1alpha1"}
	for i := 0; i < len(inOrder)-1; i++ {
		hi, lo := versionPriority(inOrder[i]), versionPriority(inOrder[i+1])
		if !hi.higherThan(lo) {
			t.Errorf("expected versionPriority(%q) to outrank versionPriority(%q), got %+v vs %+v", inOrder[i], inOrder[i+1], hi, lo)
		}
	}
}

func keysOf(m map[string]Resource) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// combineTypeName's own tests moved to internal/typename/typename_test.go
// (UBI-185) when the function itself moved there, shared with
// internal/discoverydoc -- see that package for the real overlap-trim
// test cases, including the GCP Discovery Docs one this extraction was
// done for.

// genericEnvelope builds a real, common inline response shape (an
// "errors"/"messages"/"result"/"success" wrapper, Cloudflare's own real
// generic API envelope) around whatever schema the caller passes as
// "result" -- the exact real shape sameTopLevelProperties' own inline
// fallback has to tell genuinely different real endpoints apart within.
func genericEnvelope(resultRef *openapi3.SchemaRef) *openapi3.SchemaRef {
	s := openapi3.NewObjectSchema().
		WithProperty("errors", openapi3.NewArraySchema()).
		WithProperty("messages", openapi3.NewArraySchema()).
		WithProperty("success", openapi3.NewBoolSchema())
	s.WithPropertyRef("result", resultRef)
	return openapi3.NewSchemaRef("", s)
}

// TestFindCreate_InlineEnvelopeFallback_RequiresMatchingNestedRef is the
// real, live-found UBI-222 Cloudflare bug's own proof: two completely
// unrelated real operations, both wrapping their own response in the
// identical generic envelope shape (real and common -- thousands of
// Cloudflare endpoints share it), must NOT be matched as a create/read
// pair just because their own top-level property NAMES happen to line
// up. Confirmed live: cloudflare_abuse_report's own real CREATE
// operation was wired to POST /accounts/move ("Batch move accounts...
// Not implemented," per its own real description) purely because both
// responses share this envelope -- the genuinely different real type
// each one's own "result" field wraps (AbuseReport vs
// BatchAccountMoveResponse) is exactly the real signal a name-only
// comparison could not see.
func TestFindCreate_InlineEnvelopeFallback_RequiresMatchingNestedRef(t *testing.T) {
	abuseReportRef := openapi3.NewSchemaRef("#/components/schemas/AbuseReport",
		openapi3.NewObjectSchema().WithProperty("id", openapi3.NewStringSchema()))
	batchMoveRef := openapi3.NewSchemaRef("#/components/schemas/BatchAccountMoveResponse",
		openapi3.NewObjectSchema().WithProperty("account_id", openapi3.NewStringSchema()))

	readOp := &openapi3.Operation{
		OperationID: "GetAbuseReport",
		Responses:   responses200(genericEnvelope(abuseReportRef)),
	}
	unrelatedOp := &openapi3.Operation{
		OperationID: "Accounts_batchMoveAccounts",
		Responses:   responses200(genericEnvelope(batchMoveRef)),
	}

	doc := &openapi3.T{OpenAPI: "3.0.3", Info: &openapi3.Info{Title: "t", Version: "1"}}
	doc.Paths = openapi3.NewPaths(
		openapi3.WithPath("/accounts/{account_id}/abuse-reports/{report_id}", &openapi3.PathItem{Get: readOp}),
		openapi3.WithPath("/accounts/move", &openapi3.PathItem{Post: unrelatedOp}),
	)

	resources, notes, err := Discover(doc, "cloudflare")
	if err != nil {
		t.Fatal(err)
	}
	if len(resources) != 0 {
		t.Fatalf("expected the unrelated /accounts/move operation to NOT be matched as this resource's own create -- got %d resource(s): %+v", len(resources), resources)
	}
	found := false
	for _, n := range notes {
		if strings.Contains(n.Detail, "nothing in the spec creates it") {
			found = true
		}
	}
	if !found {
		t.Errorf("expected a real 'no matching create' note (correctly skipped, not silently matched), got: %+v", notes)
	}
}

// TestFindCreate_InlineEnvelopeFallback_MatchesGenuinePair is
// TestFindCreate_InlineEnvelopeFallback_RequiresMatchingNestedRef's own
// real negative-path proof: the inline-envelope fallback must still
// match a genuine create/read pair that legitimately shares the
// identical envelope AND the identical nested "result" $ref -- the fix
// narrows the match, it does not remove the real case this fallback
// exists for.
func TestFindCreate_InlineEnvelopeFallback_MatchesGenuinePair(t *testing.T) {
	widgetRef := openapi3.NewSchemaRef("#/components/schemas/Widget",
		openapi3.NewObjectSchema().WithProperty("id", openapi3.NewStringSchema()))

	readOp := &openapi3.Operation{
		OperationID: "GetWidget",
		Responses:   responses200(genericEnvelope(widgetRef)),
	}
	createOp := &openapi3.Operation{
		OperationID: "CreateWidget",
		Responses:   responses200(genericEnvelope(widgetRef)),
	}

	doc := &openapi3.T{OpenAPI: "3.0.3", Info: &openapi3.Info{Title: "t", Version: "1"}}
	doc.Paths = openapi3.NewPaths(
		openapi3.WithPath("/widgets/{widget_id}", &openapi3.PathItem{Get: readOp}),
		openapi3.WithPath("/widgets", &openapi3.PathItem{Post: createOp}),
	)

	resources, _, err := Discover(doc, "cloudflare")
	if err != nil {
		t.Fatal(err)
	}
	if len(resources) != 1 {
		t.Fatalf("expected the genuine create/read pair (same envelope, same nested $ref) to still match, got %d: %+v", len(resources), resources)
	}
	if resources[0].CreatePath != "/widgets" || resources[0].CreateMethod != "POST" {
		t.Fatalf("expected create via POST /widgets, got %s %s", resources[0].CreateMethod, resources[0].CreatePath)
	}
}

// fullyInlineEnvelope is genericEnvelope's own even weaker real
// variant: the "result" field itself has no $ref either, a fully
// anonymous inline object -- Cloudflare's own real dominant pattern,
// confirmed live against its real spec (radar-get-entities-asn-by-id
// and post_ImageUpload both wrap an inline, un-named "result" object,
// not a $ref to any named schema at all). This is the real shape
// TestFindCreate_InlineEnvelopeFallback_RequiresMatchingNestedRef's
// own $ref-identity check has nothing to compare within -- both sides
// have an empty Ref, so that check's own guard is a no-op here, and
// only a real path relationship can tell these apart.
func fullyInlineEnvelope(resultProps ...string) *openapi3.SchemaRef {
	result := openapi3.NewObjectSchema()
	for _, p := range resultProps {
		result.WithProperty(p, openapi3.NewStringSchema())
	}
	s := openapi3.NewObjectSchema().WithProperty("success", openapi3.NewBoolSchema())
	s.WithPropertyRef("result", openapi3.NewSchemaRef("", result))
	return openapi3.NewSchemaRef("", s)
}

// TestFindCreate_InlineEnvelopeFallback_RequiresPathRelationship is the
// real, live-found UBI-222 follow-up bug's own proof: when NEITHER
// side of the inline-envelope fallback names its wrapped entity via
// $ref (Cloudflare's own real dominant pattern, not the exception --
// see fullyInlineEnvelope's own doc comment), the existing $ref-
// identity guard has nothing to compare, and degrades silently back to
// name-only matching. Confirmed live: 41 completely unrelated real
// Cloudflare resources (Radar analytics reads, DNSSEC config, Zero
// Trust gateway, Magic WAN routes, ...) all bound their own "create" to
// the same POST /accounts/{accountId}/v1/images (Cloudflare Images
// upload) purely because both sides share the generic
// {result, success} shape with no $ref anywhere. A real path
// relationship is the fix -- these two paths
// share no real structural relationship at all.
func TestFindCreate_InlineEnvelopeFallback_RequiresPathRelationship(t *testing.T) {
	readOp := &openapi3.Operation{
		OperationID: "radar-get-entities-asn-by-id",
		Responses:   responses200(fullyInlineEnvelope("asn", "name", "country")),
	}
	unrelatedOp := &openapi3.Operation{
		OperationID: "post_ImageUpload",
		Responses:   responses200(fullyInlineEnvelope("id", "filename", "uploaded")),
	}

	doc := &openapi3.T{OpenAPI: "3.0.3", Info: &openapi3.Info{Title: "t", Version: "1"}}
	doc.Paths = openapi3.NewPaths(
		openapi3.WithPath("/radar/entities/asns/{asn}", &openapi3.PathItem{Get: readOp}),
		openapi3.WithPath("/accounts/{accountId}/v1/images", &openapi3.PathItem{Post: unrelatedOp}),
	)

	resources, notes, err := Discover(doc, "cloudflare")
	if err != nil {
		t.Fatal(err)
	}
	if len(resources) != 0 {
		t.Fatalf("expected the unrelated Images-upload operation to NOT be matched as this Radar read's own create -- got %d resource(s): %+v", len(resources), resources)
	}
	found := false
	for _, n := range notes {
		if strings.Contains(n.Detail, "nothing in the spec creates it") {
			found = true
		}
	}
	if !found {
		t.Errorf("expected a real 'no matching create' note (correctly skipped, not silently matched), got: %+v", notes)
	}
}

// TestFindCreate_InlineEnvelopeFallback_MatchesFullyInlinePathRelatedPair
// is the fully-inline fallback's own real negative-path proof, matching
// the real cloudflare_image case: a genuine create/read pair, neither
// side naming its wrapped entity via $ref, whose paths share the real
// ancestor relationship (PUT/GET on the same item path -- or here,
// POST-on-collection under a read item path) must still match. The fix
// narrows the match to a real structural relationship, it does not
// require a $ref that Cloudflare's own real spec usually doesn't have.
func TestFindCreate_InlineEnvelopeFallback_MatchesFullyInlinePathRelatedPair(t *testing.T) {
	readOp := &openapi3.Operation{
		OperationID: "images_get",
		Responses:   responses200(fullyInlineEnvelope("id", "filename", "uploaded")),
	}
	createOp := &openapi3.Operation{
		OperationID: "post_ImageUpload",
		Responses:   responses200(fullyInlineEnvelope("id", "filename", "uploaded")),
	}

	doc := &openapi3.T{OpenAPI: "3.0.3", Info: &openapi3.Info{Title: "t", Version: "1"}}
	doc.Paths = openapi3.NewPaths(
		openapi3.WithPath("/accounts/{accountId}/v1/images/{imageId}", &openapi3.PathItem{Get: readOp}),
		openapi3.WithPath("/accounts/{accountId}/v1/images", &openapi3.PathItem{Post: createOp}),
	)

	resources, _, err := Discover(doc, "one")
	if err != nil {
		t.Fatal(err)
	}
	if len(resources) != 1 {
		t.Fatalf("expected the genuine, path-related, fully-inline create/read pair to still match, got %d: %+v", len(resources), resources)
	}
	if resources[0].CreatePath != "/accounts/{accountId}/v1/images" || resources[0].CreateMethod != "POST" {
		t.Fatalf("expected create via POST /accounts/{accountId}/v1/images, got %s %s", resources[0].CreateMethod, resources[0].CreatePath)
	}
}

// TestFindCreate_NestedResourceBindsToItsOwnCollectionNotItsGrandparent
// is UBI-246's own real, live-found shape, reduced.
//
// Cloudflare's AI Gateway nests real resources several levels deep and
// wraps every response in the same envelope with an inline result, so
// sameTopLevelProperties passes between a child's read and its
// grandparent's create. Being a structural ancestor was the only other
// requirement, and every ancestor qualifies at once, so the fewest-path-
// params tie-break then picked the SHALLOWEST of them. Eight distinct
// resources all bound to POST /accounts/{account_id}/ai-gateway/gateways
// while their own real creates sat unused in the same spec.
//
// The consequence was not cosmetic. Applying a cloudflare_dataset would
// have posted to the gateways collection and created a gateway.
func TestFindCreate_NestedResourceBindsToItsOwnCollectionNotItsGrandparent(t *testing.T) {
	// Inline, deliberately: a named $ref here would be caught by the
	// nested-ref check UBI-222 already added, and the real spec's
	// results are inline, which is exactly why that check cannot see
	// this one.
	inlineResult := func() *openapi3.SchemaRef {
		return openapi3.NewSchemaRef("", openapi3.NewObjectSchema().
			WithProperty("id", openapi3.NewStringSchema()))
	}
	op := func(id string) *openapi3.Operation {
		return &openapi3.Operation{OperationID: id, Responses: responses200(genericEnvelope(inlineResult()))}
	}

	doc := &openapi3.T{OpenAPI: "3.0.3", Info: &openapi3.Info{Title: "t", Version: "1"}}
	doc.Paths = openapi3.NewPaths(
		openapi3.WithPath("/accounts/{account_id}/ai-gateway/gateways",
			&openapi3.PathItem{Post: op("CreateGateway"), Get: op("ListGateways")}),
		openapi3.WithPath("/accounts/{account_id}/ai-gateway/gateways/{gateway_id}/datasets",
			&openapi3.PathItem{Post: op("CreateDataset")}),
		openapi3.WithPath("/accounts/{account_id}/ai-gateway/gateways/{gateway_id}/datasets/{id}",
			&openapi3.PathItem{Get: op("GetDataset")}),
	)

	resources, _, err := Discover(doc, "cloudflare")
	if err != nil {
		t.Fatal(err)
	}
	var dataset *Resource
	for i := range resources {
		if strings.HasSuffix(resources[i].ReadPath, "/datasets/{id}") {
			dataset = &resources[i]
		}
	}
	if dataset == nil {
		t.Fatalf("the nested dataset read was not discovered at all, got %+v", resources)
	}
	want := "/accounts/{account_id}/ai-gateway/gateways/{gateway_id}/datasets"
	if dataset.CreatePath != want {
		t.Fatalf("nested resource bound to the wrong create.\n got %s %s\nwant POST %s\nBinding a child to its grandparent's collection means applying it creates the WRONG KIND of thing.",
			dataset.CreateMethod, dataset.CreatePath, want)
	}
}

// A nested read whose own collection has no create at all must be
// skipped, never promoted onto an ancestor's create. Cloudflare's real
// .../gateways/{gateway_id}/logs/{id} is exactly this: readable and
// deletable, never creatable, and it was being reported as a resource
// whose create posted to the gateways collection.
func TestFindCreate_NestedResourceWithNoCreateOfItsOwnIsSkipped(t *testing.T) {
	inlineResult := func() *openapi3.SchemaRef {
		return openapi3.NewSchemaRef("", openapi3.NewObjectSchema().
			WithProperty("id", openapi3.NewStringSchema()))
	}
	op := func(id string) *openapi3.Operation {
		return &openapi3.Operation{OperationID: id, Responses: responses200(genericEnvelope(inlineResult()))}
	}

	doc := &openapi3.T{OpenAPI: "3.0.3", Info: &openapi3.Info{Title: "t", Version: "1"}}
	doc.Paths = openapi3.NewPaths(
		openapi3.WithPath("/accounts/{account_id}/ai-gateway/gateways",
			&openapi3.PathItem{Post: op("CreateGateway")}),
		openapi3.WithPath("/accounts/{account_id}/ai-gateway/gateways/{gateway_id}/logs/{id}",
			&openapi3.PathItem{Get: op("GetLog"), Delete: op("DeleteLog")}),
	)

	resources, notes, err := Discover(doc, "cloudflare")
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range resources {
		if strings.Contains(r.ReadPath, "/logs/") {
			t.Fatalf("a read-only nested log was promoted to a resource with create %s %s", r.CreateMethod, r.CreatePath)
		}
	}
	found := false
	for _, n := range notes {
		if strings.Contains(n.Path, "/logs/") && strings.Contains(n.Detail, "nothing in the spec creates it") {
			found = true
		}
	}
	if !found {
		t.Errorf("expected a real 'no matching create' note for the log read, got: %+v", notes)
	}
}

// Cloudflare has one path for an account and for a zone beside the two paths
// themselves. That isn't a type of its own. If the path has a place that they don't
// have, a person has to give it a name.
func TestDiscover_APathThatTheOthersWriteOut(t *testing.T) {
	const spec = `{"openapi": "3.0.0", "info": {"title": "t", "version": "1"}, "paths": {%s, %s, %s},
		"components": {"schemas": {"App": {"type": "object", "properties": {"id": {"type": "string"}, "name": {"type": "string"}}}}}}`
	at := func(path, words string) string {
		const app = `"content": {"application/json": {"schema": {"$ref": "#/components/schemas/App"}}}`
		params := ""
		if words != "" {
			params = `{"name": "where", "in": "path", "required": true, "schema": {"type": "string", "enum": [` + words + `]}}`
		}
		return fmt.Sprintf(`"%[1]s": {"parameters": [%[2]s], "post": {"requestBody": {%[3]s}, "responses": {"200": {"description": "", %[3]s}}}},
			"%[1]s/{id}": {"parameters": [%[2]s], "get": {"responses": {"200": {"description": "", %[3]s}}}, "delete": {"responses": {"204": {"description": ""}}}}`, path, params, app)
	}
	discover := func(words string) ([]Resource, error) {
		doc, err := openapi3.NewLoader().LoadFromData(fmt.Appendf(nil, spec, at("/accounts/{account_id}/apps", ""), at("/zones/{zone_id}/apps", ""), at("/{where}/{where_id}/apps", words)))
		if err != nil {
			t.Fatal(err)
		}
		resources, _, err := Discover(doc, "made")
		return resources, err
	}

	resources, err := discover(`"accounts", "zones"`)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range resources {
		got = append(got, r.ReadPath)
	}
	slices.Sort(got)
	if want := []string{"/accounts/{account_id}/apps/{id}", "/zones/{zone_id}/apps/{id}"}; !slices.Equal(got, want) {
		t.Errorf("the types are at %q, want %q", got, want)
	}

	if _, err := discover(`"accounts", "zones", "users"`); err == nil || !strings.Contains(err.Error(), "Give it a name") {
		t.Errorf("the error is %v, and it has to ask for a name", err)
	}
}

// A POST one word below the collection makes the thing if its answer says so, as
// for a copy of a video. What makes something else that is read below that word
// doesn't: every answer of Cloudflare has the same properties around the thing.
func TestFindCreate_OneWordBelow(t *testing.T) {
	says := func(id string) *openapi3.Operation {
		return &openapi3.Operation{OperationID: id, Responses: responses200(fullyInlineEnvelope("id"))}
	}
	for _, c := range []struct {
		with openapi3.NewPathsOption
		want string
	}{
		{openapi3.WithPath("/jobs/copy", &openapi3.PathItem{Post: says("copy")}), "POST /jobs/copy"},
		{openapi3.WithPath("/jobs/copy/{id}", &openapi3.PathItem{Get: says("getCopy")}), "PUT /jobs/{name}"},
	} {
		doc := &openapi3.T{OpenAPI: "3.0.3", Info: &openapi3.Info{Title: "t", Version: "1"}}
		doc.Paths = openapi3.NewPaths(
			openapi3.WithPath("/jobs/{name}", &openapi3.PathItem{Get: says("get"), Put: says("put")}),
			openapi3.WithPath("/jobs/copy", &openapi3.PathItem{Post: says("copy")}), c.with)
		all, _, err := Discover(doc, "test")
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(all, func(r Resource) bool { return r.ReadPath == "/jobs/{name}" })
		if i < 0 {
			t.Fatalf("no type for a job: %+v", all)
		}
		if got := all[i].CreateMethod + " " + all[i].CreatePath; got != c.want {
			t.Errorf("made with %s, want %s", got, c.want)
		}
	}
}
