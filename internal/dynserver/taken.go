package dynserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/ubiquex/ubx-provider-dynamic/internal/restexec"
)

// A PUT makes a thing at an address that the user chooses, and overwrites
// whatever is there. So a create with a PUT reads that address first.

// lookFor finds the operation that shows what a create with a PUT would overwrite.
// It stays nil if there is none.
func (rt *ResourceType) lookFor(doc *openapi3.T) {
	if rt.CreateMethod != http.MethodPut {
		return
	}
	if !strings.HasPrefix(rt.ReadPath, rt.CreatePath+"/{") {
		if item := doc.Paths.Find(rt.CreatePath); item != nil {
			rt.look = item.Get
		}
		return
	}
	// A PUT to a list makes one thing in it, which is read below. Or it replaces
	// the whole list, and then its body has nothing in common with one thing.
	for attr := range rt.namesOf(rt.shown, true) {
		if rt.Create.takes[attr] != nil {
			rt.look = rt.ReadOperation
		}
	}
}

// free says why a create can't be sent, or nothing.
func (rt *ResourceType) free(ctx context.Context, planned tftypes.Value) error {
	if rt.CreateMethod != http.MethodPut {
		return nil // a POST makes a new one, or the API says that it can't
	}
	if rt.look == nil {
		return fmt.Errorf("the API makes a %s with a PUT to %s, which can overwrite what is there, and has no way to see that. Nothing was sent", rt.TypeName, rt.CreatePath)
	}
	at, names, attrs := rt.CreatePath, rt.CreatePathParams, rt.CreatePathParamAttr
	if rt.look == rt.ReadOperation {
		at, names, attrs = rt.ReadPath, rt.PathParams, rt.PathParamAttr
	}
	var err error
	if rt.given != nil && rt.look == rt.ReadOperation {
		// The API gives a new one its ID, unless the body has one. Then it
		// changes the one that has it.
		id := rt.sent(planned)
		if id == "" {
			return nil
		}
		if planned, err = rt.given.put(planned, id); err != nil {
			return err
		}
	}
	params, err := extractStringAttrs(planned, names, attrs)
	if err != nil {
		return fmt.Errorf("nobody can see whether it is there already, and a create could overwrite it. Nothing was sent. %w", err)
	}
	path, err := rt.address(at, rt.look, params)
	if err != nil {
		return err
	}
	switch _, _, _, err := rt.ask(ctx, rt.look, restexec.Call{Method: http.MethodGet, Path: path}); {
	case restexec.IsNotFound(err):
		return nil
	case err != nil:
		return fmt.Errorf("the read that says whether it is there already failed. Nothing was sent. %w", err)
	}
	return errors.New(rt.exists(path))
}

// notThereYet is that the API answered the read before a create with something
// else than a 404, and says in it that something isn't there. That can be what
// the new thing is in, made a moment ago in the same change and not to be seen
// yet. ubx tries such a create again, by these words in its error, and only if it
// has no mark for "nothing was sent" (looksNotFound in core/executor/ship.go).
func notThereYet(err error) bool {
	var refused *restexec.APIError
	if !errors.As(err, &refused) {
		return false
	}
	text := strings.ToLower(refused.Text())
	return slices.ContainsFunc([]string{"not found", "does not exist", "doesn't exist", "no such", "cannot be found", "could not be found"}, func(words string) bool {
		return strings.Contains(text, words)
	})
}

// exists is the answer to a create of something that is there.
func (rt *ResourceType) exists(path string) string {
	path, _, _ = strings.Cut(path, "?")
	return fmt.Sprintf("there is a %s at %s already. A create would overwrite it, so nothing was changed. If it is to belong to this stack, adopt it. It can also come from an earlier attempt to create it.", rt.TypeName, path)
}

// fresh are the headers of a create. If-None-Match closes the time between the
// read and the PUT, where the API knows it: with "*" it makes a new thing and
// changes none.
func (rt *ResourceType) fresh() map[string]string {
	out := map[string]string{}
	if n := rt.Needs[rt.CreateOperation]; n.match {
		out["If-Match"] = "*"
	} else if n.fresh && rt.CreateMethod == http.MethodPut {
		out["If-None-Match"] = "*"
	}
	return out
}
