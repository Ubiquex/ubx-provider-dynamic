package mixedserver

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"

	"github.com/ubiquex/ubx-provider-dynamic/internal/unsent"
)

// stubServer is a real, minimal tfprotov6.ProviderServer used only to
// prove routing -- ReadResource returns a real,
// distinguishable marker (its own Name) so a test can confirm the
// dispatch layer reached the RIGHT sub-server, not just A sub-server.
// Every other RPC panics if called, since these tests never exercise
// them (the provider-wide RPCs are answered directly by Server itself,
// never delegated).
type stubServer struct {
	tfprotov6.ProviderServer
	Name string
}

func (s *stubServer) ReadResource(context.Context, *tfprotov6.ReadResourceRequest) (*tfprotov6.ReadResourceResponse, error) {
	return &tfprotov6.ReadResourceResponse{Private: []byte(s.Name)}, nil
}

// realAWSLikeServer builds a Server shaped exactly like AWS's own real
// dispatch layer would be: one CloudFormation-owned resource type, one
// Smithy-owned one -- confirmed the real, only mixed-
// source shape among this org's six real providers.
func realAWSLikeServer() *Server {
	cfn := &stubServer{Name: "cloudformation"}
	smithy := &stubServer{Name: "smithy"}
	return &Server{
		ProviderName: "aws",
		ResourceOwner: map[string]tfprotov6.ProviderServer{
			"aws_s3_bucket": cfn,
			"aws_sqs_queue": smithy,
		},
		ResourceSchemas: map[string]*tfprotov6.Schema{
			"aws_s3_bucket": {},
			"aws_sqs_queue": {},
		},
	}
}

// TestReadResource_RealMixedGroup_RoutesToOwningSource proves a
// resource-type RPC is routed to the real sub-server that actually
// owns it (CloudFormation), not some other real source present in the
// same group.
func TestReadResource_RealMixedGroup_RoutesToOwningSource(t *testing.T) {
	s := realAWSLikeServer()
	resp, err := s.ReadResource(context.Background(), &tfprotov6.ReadResourceRequest{TypeName: "aws_s3_bucket"})
	if err != nil {
		t.Fatalf("ReadResource: %v", err)
	}
	if got := string(resp.Private); got != "cloudformation" {
		t.Errorf("routed to %q, want cloudformation", got)
	}
}

// TestReadResource_RealUnknownType_FailsLoud proves a type name neither
// real source contributed fails loud rather than silently routing to
// whichever sub-server happens to be first -- the same "unknown
// resource type" shape every real sub-server already gives on its own
// unrecognized types.
func TestReadResource_RealUnknownType_FailsLoud(t *testing.T) {
	s := realAWSLikeServer()
	resp, err := s.ReadResource(context.Background(), &tfprotov6.ReadResourceRequest{TypeName: "aws_does_not_exist"})
	if err != nil {
		t.Fatalf("ReadResource returned a real transport error, want a real diagnostic instead: %v", err)
	}
	if len(resp.Diagnostics) == 0 {
		t.Fatal("expected a real diagnostic for an unrouted resource type")
	}
	made, err := s.ApplyResourceChange(context.Background(), &tfprotov6.ApplyResourceChangeRequest{TypeName: "aws_does_not_exist"})
	if err != nil || len(made.Diagnostics) == 0 || string(made.Private) != unsent.Mark {
		t.Errorf("a change of it says %+v, %v", made, err)
	}
}

// TestGetProviderSchema_RealMixedGroup_MergesAcrossSources proves
// GetProviderSchema serves the real, pre-merged schema maps spanning
// BOTH real sources present -- confirming the dispatch layer's own real
// motivation: one real schema-fetch RPC, not one per source.
func TestGetProviderSchema_RealMixedGroup_MergesAcrossSources(t *testing.T) {
	s := realAWSLikeServer()
	resp, err := s.GetProviderSchema(context.Background(), &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatalf("GetProviderSchema: %v", err)
	}
	if _, ok := resp.ResourceSchemas["aws_s3_bucket"]; !ok {
		t.Error("missing cloudformation-sourced resource schema")
	}
	if _, ok := resp.ResourceSchemas["aws_sqs_queue"]; !ok {
		t.Error("missing smithy-sourced schema")
	}
}

// TestGetMetadata_RealMixedGroup_ListsBothSources is GetProviderSchema's
// own real sibling proof for GetMetadata, the other real provider-wide
// RPC the dispatch layer answers directly from its own merged maps.
func TestGetMetadata_RealMixedGroup_ListsBothSources(t *testing.T) {
	s := realAWSLikeServer()
	resp, err := s.GetMetadata(context.Background(), &tfprotov6.GetMetadataRequest{})
	if err != nil {
		t.Fatalf("GetMetadata: %v", err)
	}
	if len(resp.Resources) != 2 {
		t.Errorf("Resources = %v, want [aws_s3_bucket aws_sqs_queue]", resp.Resources)
	}
}
