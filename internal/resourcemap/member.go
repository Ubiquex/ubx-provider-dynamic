package resourcemap

import (
	"fmt"
	"slices"

	"github.com/getkin/kin-openapi/openapi3"

	"github.com/ubiquex/ubx-provider-dynamic/internal/discoverydoc"
	"github.com/ubiquex/ubx-provider-dynamic/internal/typename"
)

// ofMember is what the name of a thing gets behind it, for one member with one role in
// the policy of the thing. There is no type for a whole policy, and none for
// everybody with a role: one mistake with it locks everybody out.
const ofMember = "_iam_member"

// membersOf has a type for each policy in a document of Google. Its read is the one of
// the policy, and its create and its delete are both the write of it. Its name
// is that of the thing, also if the thing itself has no type: nobody makes an
// organization, and its rights are among the most important ones.
func membersOf(doc *openapi3.T, fixed *typename.Fixed, provider, version string) ([]Resource, []Note, error) {
	paths := discoverydoc.Policies(doc)
	slices.SortStableFunc(paths, func(a, b string) int { // as in nameAll
		switch x, y := typename.Apart(address(doc, a)), typename.Apart(address(doc, b)); {
		case x == y:
			return 0
		case x:
			return 1
		}
		return -1
	})
	var out []Resource
	var notes []Note
	taken := map[string]string{}
	for _, path := range paths {
		item := doc.Paths.Value(path)
		of := discoverydoc.OwnOf(item.Get).Policy.Of
		thing := address(doc, of)
		if same := fixed.Same(thing); same != "" {
			notes = append(notes, Note{Path: path, Detail: fmt.Sprintf("the thing is %s, and ubx uses its other address", same), NoType: true})
			continue
		}
		var names []string
		if name := fixed.At(thing); name != "" {
			names = []string{name + ofMember}
		} else {
			for _, name := range typename.Names(provider, thing) {
				if fixed.Of(name) == "" { // the name of another thing says something wrong here
					names = append(names, name+ofMember)
				}
			}
		}
		name, err := fixed.Choose(address(doc, path), names, taken)
		if err != nil {
			return nil, nil, err
		}
		out = append(out, Resource{
			TypeName: name, Names: names, Address: address(doc, path),
			ReadPath: path, ReadOperation: item.Get,
			CreatePath: path, CreateMethod: "PUT", CreateOperation: item.Put,
			DeleteOperation: item.Put,
			APIVersion:      version,
			PathParams:      pathParams(of), CreatePathParams: pathParams(of),
		})
	}
	return out, notes, nil
}
