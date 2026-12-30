package dynserver

import (
	"context"
	"errors"
	"net/http"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/ubiquex/ubx-provider-dynamic/internal/names"
	"github.com/ubiquex/ubx-provider-dynamic/internal/restexec"
)

// match is the If-Match header for a write that wants one, or nil. With it the
// API refuses the write if somebody else has changed the thing meanwhile.
//
// ubx reads a thing right before a change, so the ETag in the state is a fresh
// one. Many services give it only in the header of a read, and then one is made
// here. "*" stands for whatever is there, and is only sent if a read has no
// ETag at all.
func (rt *ResourceType) match(ctx context.Context, op *openapi3.Operation, state tftypes.Value, params map[string]string) (map[string]string, error) {
	if !rt.Needs[op].match {
		return nil, nil
	}
	was, err := names.Object(state)
	if err != nil {
		return nil, err
	}
	tag := etag(was)
	if tag == "" {
		path, err := rt.address(rt.ReadPath, rt.ReadOperation, params)
		if err != nil {
			return nil, err
		}
		_, body, header, err := rt.ask(ctx, restexec.Call{Method: "GET", Path: path})
		if err != nil {
			return nil, err
		}
		if tag = header.Get("ETag"); tag == "" {
			tag = etag(body)
		}
	}
	if tag == "" {
		tag = "*"
	}
	return map[string]string{"If-Match": tag}, nil
}

// unmatched is the If-Match header for a create that wants one. There is no ETag
// to send for a thing that isn't there.
func (rt *ResourceType) unmatched() map[string]string {
	if !rt.Needs[rt.CreateOperation].match {
		return nil
	}
	return map[string]string{"If-Match": "*"}
}

// etag is the one in an answer, or in a state.
func etag(v any) string {
	for _, name := range []string{"etag", "eTag", "e_tag"} {
		for _, path := range [][]string{{name}, {"properties", name}} {
			if tag := text(v, path...); tag != "" {
				return tag
			}
		}
	}
	return ""
}

// meanwhile adds to the answer of the API what it means that an If-Match didn't
// match.
func meanwhile(header map[string]string, err error) string {
	var refused *restexec.APIError
	if header["If-Match"] != "" && errors.As(err, &refused) && refused.StatusCode == http.StatusPreconditionFailed {
		return "It was changed after ubx had read it, so nothing was done. Plan again to see what is there now. " + err.Error()
	}
	return err.Error()
}
