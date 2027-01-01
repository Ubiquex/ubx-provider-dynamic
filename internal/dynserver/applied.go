package dynserver

import (
	"fmt"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// applied is where "kubectl apply" keeps what it was last given, as one text with the
// whole thing in it. For a Secret that is all of its data once more, and it would get
// into the ledger of whoever adopts it. kubectl writes it and compares with it, and
// nobody sets it by hand:
// https://kubernetes.io/docs/reference/labels-annotations-taints/#kubectl-kubernetes-io-last-applied-configuration
//
// So no state has it, no change takes it away, and nobody can write it in a config.
const applied = "kubectl.kubernetes.io/last-applied-configuration"

func (rt *ResourceType) inKubernetes() bool {
	return rt.ReadOperation != nil && rt.ReadOperation.Extensions["x-kubernetes-action"] != nil
}

// withoutApplied takes it out of what an answer says, by the names of the attributes. If
// it was the only annotation, there are none.
func (rt *ResourceType) withoutApplied(shown any) {
	meta := asObject(asObject(shown)["metadata"])
	all := asObject(meta["annotations"])
	if _, has := all[applied]; !has || !rt.inKubernetes() {
		return
	}
	if delete(all, applied); len(all) == 0 {
		delete(meta, "annotations")
	}
}

// keepApplied changes the body of a merge patch that takes out all annotations. A null
// in their place would take out this one too, which the state says nothing of.
func (c *change) keepApplied(body map[string]any) {
	meta := asObject(body["metadata"])
	if v, says := meta["annotations"]; !says || v != nil || !c.rt.inKubernetes() {
		return
	}
	each := map[string]any{}
	for name := range asObject(asObject(c.was["metadata"])["annotations"]) {
		each[name] = nil
	}
	meta["annotations"] = each
}

// writable is why a config or a planned state can't be taken, or nil.
func (rt *ResourceType) writable(v *tfprotov6.DynamicValue) error {
	if v == nil || !rt.inKubernetes() {
		return nil
	}
	is, err := v.Unmarshal(rt.ObjectType)
	if err != nil || is.IsNull() {
		return err
	}
	var all map[string]tftypes.Value
	if err := is.As(&all); err != nil {
		return err
	}
	annotations, ok := attrAt(all, "metadata.annotations")
	var each map[string]tftypes.Value
	if !ok || annotations.IsNull() || !annotations.IsKnown() || annotations.As(&each) != nil {
		return nil
	}
	if _, has := each[applied]; has {
		return fmt.Errorf("the annotation %s can't be set. kubectl writes it, with everything in the thing once more, and for a Secret that is its data in clear. Leave it out. If the thing has it, it stays there", applied)
	}
	return nil
}
