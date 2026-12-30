package circle

import (
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// checkOpen looks for lists and maps whose elements are open. They could be a
// text and a number, and terraform-plugin-go refuses that, or panics. Such a
// list is open as a whole.
func checkOpen(t *testing.T, s *Snapshot) {
	t.Helper()
	var all []string
	for name, is := range s.p.schemas {
		all = append(all, openElements(is.object, name)...)
	}
	slices.Sort(all)
	for i, at := range all {
		if i == 20 {
			t.Errorf("and %d more", len(all)-i)
			break
		}
		t.Errorf("%s has open elements, and it isn't open itself", at)
	}
}

// openElements are the lists and maps with open elements in a type.
func openElements(typ tftypes.Type, at string) (out []string) {
	var of tftypes.Type
	switch typ := typ.(type) {
	case tftypes.Object:
		for name, in := range typ.AttributeTypes {
			out = append(out, openElements(in, at+"."+name)...)
		}
		return out
	case tftypes.List:
		of = typ.ElementType
	case tftypes.Set:
		of = typ.ElementType
	case tftypes.Map:
		of = typ.ElementType
	default:
		return nil
	}
	if of.Is(tftypes.DynamicPseudoType) {
		return []string{at}
	}
	return openElements(of, at+"[]")
}
