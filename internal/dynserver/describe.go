package dynserver

import (
	"github.com/getkin/kin-openapi/openapi3"

	"github.com/ubiquex/ubx-provider-dynamic/internal/about"
	"github.com/ubiquex/ubx-provider-dynamic/internal/resourcemap"
)

// describe is what the type is, in words.
func (rt *ResourceType) describe(doc *openapi3.T) string {
	var t about.Texts
	_, answer := resourcemap.ResponseSchema(rt.ReadOperation)
	for _, s := range []*openapi3.Schema{rt.shown, answer, resourcemap.RequestBodySchema(rt.CreateOperation)} {
		if s != nil {
			t.Thing = append(t.Thing, s.Description, s.Title)
		}
	}
	if op := rt.CreateOperation; op != nil {
		t.Create = []string{op.Description, op.Summary}
		if len(op.Tags) > 0 {
			t.Tag = op.Tags[0]
			if tag := doc.Tags.Get(t.Tag); tag != nil {
				t.OfTag = tag.Description
			}
		}
	}
	t.In, t.Service = about.Place(rt.Resource.Address)
	text, from := about.Of(rt.TypeName, t)
	rt.SaidBy = from
	return text
}
