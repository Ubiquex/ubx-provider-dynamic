package circle

import (
	"bytes"
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/ubiquex/ubx-provider-dynamic/internal/standin"
)

// Tally says how many of the properties in the specs a provider has an attribute
// for. A property counts once for each path in a type that leads to it.
type Tally struct {
	// Properties are all of them. Attributes are the ones with an attribute, and
	// Open the ones inside an attribute that the schema leaves open: any value
	// can be there, and nothing says which.
	Properties, Attributes, Open int
	// Unsaid are the attributes for which the schema doesn't say who sets them.
	Unsaid int
	// Plain are the ones that the spec calls a secret, where neither the attribute nor
	// one around it is sensitive.
	Plain []string
	// Lost are the ones without an attribute, by why. The words are in Losses.
	Lost map[string]int
	// Types has how many each type loses, and Example the path of one.
	Types   map[string]int
	Example map[string]string
}

// Losses say why a property has no attribute.
var Losses = map[string]string{
	string(standin.Own):    "the schema lists it as its own",
	string(standin.Part):   "it is in an allOf",
	string(standin.Nested): "it is in an allOf inside an allOf",
	string(standin.Union):  "it is in one of a oneOf or an anyOf",
	string(standin.OfKind): "it is in one of the kinds of a schema with a discriminator",
	twice:                  "the schema has two properties of this name, or this is inside one of them, and the other one counts",
	change:                 "only a request that changes the thing has it",
	hollow:                 "the attribute is for an object that nothing can be in",
	value:                  "the attribute is for a value of another kind",
}

const twice, change, hollow, value = "twice", "change", "hollow", "value"

// counted is a stand-in that has read the spec of a type.
type counted interface {
	Properties(method, create, read string) (standin.Property, error)
	Inside(standin.Property, []string) ([]standin.Property, []string)
}

// place is where a value goes in a state.
type place struct {
	typ  tftypes.Type
	in   []attribute // what the schema says of what is inside
	lost string      // why there is no place
	// safe is that a value here is in something sensitive, and must that the spec calls
	// something around it a secret.
	safe, must bool
}

// Tally compares the schemas with the specs.
func (s *Snapshot) Tally() (Tally, error) {
	all := Tally{Lost: map[string]int{}, Types: map[string]int{}, Example: map[string]string{}}
	var mu sync.Mutex
	var wg sync.WaitGroup
	var failed error
	slots := make(chan struct{}, 4)
	for member, types := range s.defs {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			one := Tally{Lost: map[string]int{}, Types: map[string]int{}, Example: map[string]string{}}
			var err error
			for _, d := range types {
				var spec counted = s.apis[member]
				if s.aws != nil {
					spec = s.aws.Type(d.readAt)
				}
				var p standin.Property
				if p, err = spec.Properties(d.method, d.createPath, d.readAt); err != nil {
					err = fmt.Errorf("%s: %w", d.name, err)
					break
				}
				sch := s.p.schemas[d.name]
				one.add(d.name, spec, p, nil, place{typ: sch.object, in: sch.attributes})
			}
			mu.Lock()
			defer mu.Unlock()
			failed = cmp.Or(failed, err)
			all.join(one)
		})
	}
	wg.Wait()
	return all, failed
}

func (t *Tally) join(o Tally) {
	t.Properties, t.Attributes, t.Open = t.Properties+o.Properties, t.Attributes+o.Attributes, t.Open+o.Open
	t.Unsaid += o.Unsaid
	t.Plain = append(t.Plain, o.Plain...)
	for why, n := range o.Lost {
		t.Lost[why] += n
	}
	maps.Copy(t.Types, o.Types)
	maps.Copy(t.Example, o.Example)
}

// add counts what is inside p, which goes to a place in the state.
func (t *Tally) add(name string, spec counted, p standin.Property, above []string, at place) {
	inside, above := spec.Inside(p, above)
	for _, q := range inside {
		if q.Name == "" {
			next := at.element()
			next.must = at.must || q.Secret
			t.plain(name, q, next)
			t.add(name, spec, q, above, next)
			continue
		}
		t.Properties++
		next, said := at.property(p, q)
		next.must = at.must || q.Secret
		t.plain(name, q, next)
		switch {
		case next.lost != "":
			t.Lost[next.lost]++
			if t.Types[name]++; t.Example[name] == "" {
				t.Example[name] = q.Path
			}
		case at.open():
			t.Open++
		default:
			t.Attributes++
			if !said {
				t.Unsaid++
			}
		}
		t.add(name, spec, q, above, next)
	}
}

// plain notes a value that should be a secret and isn't. A number, a flag or
// one of a few words is none, and for an object it is what is in it that counts.
func (t *Tally) plain(name string, q standin.Property, at place) {
	_, isObject := at.typ.(tftypes.Object)
	if at.must && !at.safe && !q.Listed && at.lost == "" && !isObject && !at.typ.Is(tftypes.Bool) && !at.typ.Is(tftypes.Number) && len(at.in) == 0 {
		t.Plain = append(t.Plain, name+" "+q.Path)
	}
}

func (at place) open() bool { return at.typ != nil && at.typ.Is(tftypes.DynamicPseudoType) }

// element is the place of an element of a list or a map.
func (at place) element() place {
	switch t := at.typ.(type) {
	case tftypes.List:
		return place{typ: t.ElementType, in: at.in, lost: at.lost, safe: at.safe}
	case tftypes.Map:
		return place{typ: t.ElementType, in: at.in, lost: at.lost, safe: at.safe}
	}
	return at
}

// property is the place of a property of p, and whether the schema says who sets
// it.
func (at place) property(p, q standin.Property) (next place, said bool) {
	if at.lost != "" || at.open() {
		return at, false
	}
	obj, ok := at.typ.(tftypes.Object)
	if !ok {
		return place{lost: value}, false
	}
	attr := snake(q.Name)
	if _, ok := obj.AttributeTypes[attr]; !ok {
		return place{lost: whyLost(p, q)}, false
	}
	next.typ, next.safe = obj.AttributeTypes[attr], at.safe
	if i := slices.IndexFunc(at.in, func(a attribute) bool { return a.name == attr }); i >= 0 {
		next.in, next.safe, said = at.in[i].in, at.safe || at.in[i].sensitive, true
	}
	if nothing(next.typ) {
		return place{lost: hollow}, false
	}
	if !fits(q.Kind, next.typ) {
		return place{lost: value}, false
	}
	return next, said
}

func whyLost(p, q standin.Property) string {
	switch {
	case q.OnlyInChange:
		return change
	case p.Twice && q.Way == standin.Own:
		return twice
	}
	return string(q.Way)
}

// nothing says whether no value can be in an attribute of a type.
func nothing(t tftypes.Type) bool {
	switch t := t.(type) {
	case tftypes.Object:
		return len(t.AttributeTypes) == 0
	case tftypes.List:
		return nothing(t.ElementType)
	case tftypes.Map:
		return nothing(t.ElementType)
	}
	return false
}

// fits says whether a value of a kind can be in an attribute of a type.
func fits(kind string, t tftypes.Type) bool {
	is := ""
	switch _, isObject := t.(tftypes.Object); {
	case t.Is(tftypes.DynamicPseudoType):
		return true
	case isObject:
		is = "object"
	case t.Is(tftypes.List{}):
		is = "array"
	case t.Is(tftypes.Map{}):
		is = "map"
	case t.Is(tftypes.String):
		is = "string"
	case t.Is(tftypes.Number):
		is = "number"
	case t.Is(tftypes.Bool):
		is = "boolean"
	}
	return kind == "" || kind == is
}

// lines are the tally as its file has it.
func (t Tally) lines() []string {
	out := []string{
		fmt.Sprintf("properties\t%d", t.Properties),
		fmt.Sprintf("with an attribute\t%d", t.Attributes),
		fmt.Sprintf("inside an open attribute\t%d", t.Open),
		fmt.Sprintf("doesn't say who sets it\t%d", t.Unsaid),
	}
	for _, why := range slices.Sorted(maps.Keys(t.Lost)) {
		out = append(out, fmt.Sprintf("without an attribute: %s\t%d", why, t.Lost[why]))
	}
	for _, name := range slices.Sorted(maps.Keys(t.Types)) {
		out = append(out, fmt.Sprintf("%s\t%d\t%s", name, t.Types[name], t.Example[name]))
	}
	return out
}

func (t Tally) file(provider string) []byte {
	var out bytes.Buffer
	fmt.Fprintf(&out, "# %s: the properties in the requests and answers of its types, and the attributes for them (Losses in attributes.go).\n", provider)
	fmt.Fprintf(&out, "# Below the numbers is each type that loses some, how many, and the first of them. go test ./internal/circle -update writes this file.\n")
	fmt.Fprintln(&out, strings.Join(t.lines(), "\n"))
	return out.Bytes()
}
