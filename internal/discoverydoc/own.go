package discoverydoc

import "github.com/getkin/kin-openapi/openapi3"

// extension is the name under which an operation of the OpenAPI document has
// its Own.
const extension = "x-google"

// Own is what an operation of Google has that OpenAPI has no word for. The code
// that is the same for every provider reads it where it reads the extensions of
// Azure.
type Own struct {
	// Method and Path are where the operation is sent, if that isn't where it
	// stands in the document. A few things are deleted with a POST, or at the
	// address of their collection.
	Method, Path string

	// Query has the parameters of the query whose value is known: the name there,
	// and the parameter of the path of the thing, or the attribute, that has the
	// value.
	Query map[string]string

	// If are the ones that are sent if the thing has a value of that name. A user
	// of MySQL is found by its name and its host.
	If []string

	// RequestID is the parameter of the query that makes a second attempt the
	// same request as the first one, or "".
	RequestID string

	// Name is that the body has a name, which is the whole path of the thing, and
	// Refer the property of the body that has the ID and the parents of the thing
	// beside each other, as BigQuery wants them.
	Name  bool
	Refer string

	// In is the property of the body that has the thing, if the body is around
	// it, as in CreateClusterRequest. Beside are the ones next to it that the user
	// writes, and ID is the one that has the ID.
	In     string
	Beside []string
	ID     string

	// Gives says who gives a new thing its ID, "user" or "api", and At where the
	// body or the answer has it. The first has no At if the ID is in the path or
	// in the query. "" is that the document doesn't say it in a way that is
	// Google's own, and the rule for all providers counts.
	Gives string
	At    []string

	// Change is how the operation changes a thing, or nil if it doesn't. A PUT can
	// also be the one that makes it.
	Change *Change

	// Secret is what only the answer to a create has beside the thing, and nobody can
	// ask for later: the secret of an HMAC key.
	Secret string

	// Apart, at the read of a thing, has the attributes that the API changes with a
	// method of its own, which the provider doesn't send, and the name of that.
	Apart map[string]string

	// Gone, at the read of a thing, has the properties that say that it is
	// destroyed, although it can be read: the value, or "" for any.
	Gone map[string]string

	// Policy, at the read of a policy, is what that and the write look like. It is nil for
	// everything else.
	Policy *Policy

	// Work is what the answer says of work that goes on, or nil if the answer is
	// the thing itself.
	Work *Work
}

// Work is an answer that is an operation: how one sees that it has ended, and
// where one asks.
type Work struct {
	// Done is that it has a done, and at the end an error or a response with the
	// thing. Otherwise it has a status, which is DONE at the end.
	Done bool
	// Version is in front of the name of an operation with a done, which is the
	// rest of its path.
	Version string
	// Paths are where the others can be asked for. The first one whose parameters
	// are known counts. The last parameter is the name of the operation.
	Paths []string
	// Named is the property with the name.
	Named string
}

// Is is whether an operation is from a Discovery document.
func Is(op *openapi3.Operation) bool {
	if op == nil {
		return false
	}
	_, ok := op.Extensions[extension].(*Own)
	return ok
}

// OwnOf is what Google has of its own in an operation. It is never nil.
func OwnOf(op *openapi3.Operation) *Own {
	if op != nil {
		if own, ok := op.Extensions[extension].(*Own); ok {
			return own
		}
	}
	return &Own{}
}
