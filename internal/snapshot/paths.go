package snapshot

import (
	"cmp"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/ubiquex/ubx-provider-dynamic/internal/discoverydoc"
	"github.com/ubiquex/ubx-provider-dynamic/internal/dynserver"
	"github.com/ubiquex/ubx-provider-dynamic/internal/resourcemap"
	uschema "github.com/ubiquex/ubx-provider-dynamic/internal/schema"
	"github.com/ubiquex/ubx-provider-dynamic/internal/typename"
)

// Path is a path of a specification, and what became of it.
type Path struct {
	Member, Path string

	// Address is what the name is from. See typename.Address.
	Address string

	// Deletes is that the path can be read and deleted.
	Deletes bool

	// Type is the name of its type, if it has one, and Why is the reason that it
	// isn't offered. One of them is there, or both.
	Type, Why string

	// Names is what the type can be called by the rule, the shortest first.
	Names []string

	version string
}

// Paths has the paths of an OpenAPI group that a type could be made from, by
// member and path. What can be read and deleted is there in any case, so nothing
// goes missing without a reason.
func Paths(snap *Snapshot) ([]Path, error) {
	members := snap.MemberNamesByMode(ModeResource)
	parts := make([][]Path, len(members))
	errs := make([]error, len(members))
	var wg sync.WaitGroup
	slots := make(chan struct{}, runtime.GOMAXPROCS(0)) // Azure has hundreds of members
	for i, name := range members {
		wg.Go(func() {
			slots <- struct{}{}
			parts[i], errs[i] = pathsOf(name, snap.Members[name])
			<-slots
		})
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return nil, err
		}
	}
	all := slices.Concat(parts...)
	has := map[string]int{} // type -> its place in all
	for i, p := range all {
		if p.Type == "" || p.Why != "" {
			continue
		}
		j, twice := has[p.Type]
		if !twice {
			has[p.Type] = i
			continue
		}
		if !strings.EqualFold(all[j].Address, p.Address) || all[j].version == p.version {
			return nil, fmt.Errorf("%w: %q is the name of %s in %s and of %s in %s", ErrDuplicateWireType, p.Type, all[j].Path, all[j].Member, p.Path, p.Member)
		}
		older := i
		if all[j].version < p.version {
			older, has[p.Type] = j, i
		}
		all[older].Why = "a newer specification has the same address"
	}
	return all, nil
}

// pathsOf is Paths for one member.
func pathsOf(name string, member *MemberSnapshot) ([]Path, error) {
	if !member.SchemaSource.translated() || member.Mode != ModeResource {
		return nil, nil
	}
	doc, err := member.document()
	if err != nil {
		return nil, fmt.Errorf("member %q: %w", name, err)
	}
	uschema.FindKinds(doc)
	provider := cmp.Or(member.WireName, name)
	all, notes, err := resourcemap.Discover(doc, provider)
	if err != nil {
		return nil, fmt.Errorf("member %q: %w", name, err)
	}
	var out []Path
	for _, res := range all {
		out = append(out, Path{Member: name, Path: res.ReadPath, Address: res.Address, Deletes: res.DeleteOperation != nil, Type: res.TypeName, Why: dynserver.NotOffered(doc, res), Names: res.Names, version: res.APIVersion})
	}
	for _, n := range notes {
		if item := doc.Paths.Find(n.Path); n.NoType && item != nil && item.Delete != nil {
			out = append(out, Path{Member: name, Path: n.Path, Address: typename.Address(discoverydoc.At(doc) + n.Path), Deletes: true, Why: n.Detail})
		}
	}
	slices.SortFunc(out, func(a, b Path) int { return cmp.Compare(a.Path, b.Path) })
	return out, nil
}
