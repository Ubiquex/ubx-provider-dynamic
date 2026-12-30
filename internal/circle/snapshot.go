package circle

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/ubiquex/ubx-provider-dynamic/internal/snapshot"
	"github.com/ubiquex/ubx-provider-dynamic/internal/standin"
)

// Options are for a run.
type Options struct {
	// Forgive has the reasons that don't stop a type, by its name, to see what
	// is behind them.
	Forgive map[string]map[standin.Reason]bool
	// Only is the names of the types to run. All of them if it is empty.
	Only []string
	// Full is a round with everything that a user can set, and with a change of
	// everything that can be changed.
	Full bool
	// Then is called with each type that has run, by its member, while others
	// still do. Nothing else uses the stand-in of the type meanwhile.
	Then func(member string, d definition)
}

// Snapshot is a published snapshot that is ready to run.
type Snapshot struct {
	name string
	snap *snapshot.Snapshot
	defs map[string][]definition // by member
	apis map[string]*standin.Standin
	aws  *standin.CloudControl
	p    *provider
	srv  *httptest.Server
	dir  string
	// google has the types of a provider that nothing can be sent to, by member,
	// and docs what the stand-in reads of their specs.
	google map[string][]definition
	docs   map[string]*standin.Standin
}

// Open copies the snapshot at dir with the address of a stand-in in it and no
// login, and starts the binary on the copy.
//
// A published snapshot has a fixed address and says which login to use. Both
// are fields of a member (base_url and auth), and nothing else of the copy
// differs. The way that ubx will get an address and a login to a provider is
// ADR 0021 and isn't built yet.
func Open(binary, dir string) (*Snapshot, error) {
	s := &Snapshot{apis: map[string]*standin.Standin{}, defs: map[string][]definition{}}
	var err error
	if s.snap, err = snapshot.LoadSplit(dir); err != nil {
		return nil, err
	}
	s.name = s.snap.Provider
	s.srv = httptest.NewServer(http.HandlerFunc(s.serve))
	if s.dir, err = os.MkdirTemp("", "circle-"); err != nil {
		return nil, err
	}

	var wg sync.WaitGroup
	errs := make(chan error, 2)
	wg.Go(func() {
		err := s.copy(dir)
		if err == nil {
			s.p, err = start(binary, s.name, s.dir)
		}
		errs <- err
	})
	wg.Go(func() { errs <- s.define() })
	wg.Wait()
	if err := cmpFirst(<-errs, <-errs); err != nil {
		s.Close()
		return nil, err
	}
	if s.aws == nil { // the provider asks AWS only every five seconds
		s.p.patience = 20 * time.Second
	}
	return s, nil
}

func cmpFirst(a, b error) error {
	if a != nil {
		return a
	}
	return b
}

func (s *Snapshot) Close() {
	if s.p != nil {
		s.p.stop()
	}
	s.srv.Close()
	os.RemoveAll(s.dir)
}

func (s *Snapshot) copy(dir string) error {
	if err := os.Mkdir(filepath.Join(s.dir, "members"), 0o755); err != nil {
		return err
	}
	for _, name := range []string{"manifest.json", "identity.json"} {
		if raw, err := os.ReadFile(filepath.Join(dir, name)); err == nil {
			if err := os.WriteFile(filepath.Join(s.dir, name), raw, 0o644); err != nil {
				return err
			}
		}
	}
	for name := range s.snap.Members {
		raw, err := os.ReadFile(filepath.Join(dir, "members", name+".json"))
		if err != nil {
			return err
		}
		var m map[string]json.RawMessage
		if err := json.Unmarshal(raw, &m); err != nil {
			return err
		}
		m["base_url"], _ = json.Marshal(s.srv.URL + "/" + name)
		m["auth"] = json.RawMessage("{}")
		if raw, err = json.Marshal(m); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(s.dir, "members", name+".json"), raw, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// define asks the provider's own code which operations each type is made of,
// and makes a stand-in for each member. The stand-in gets the spec and nothing
// of that.
func (s *Snapshot) define() error {
	for name, m := range s.snap.Members {
		if m.SchemaSource == snapshot.SchemaSourceCloudFormation {
			types, err := snapshot.MergeCloudFormationGroup(s.snap.SubsetBySource(snapshot.SchemaSourceCloudFormation))
			if err != nil {
				return err
			}
			for served, t := range types {
				s.defs[name] = append(s.defs[name], definition{name: served, readAt: t.TypeName})
			}
			s.aws, err = standin.NewCloudControl(m.RawSpec)
			return err
		}
	}
	if src, err := s.snap.GroupSchemaSource(); err != nil || src != snapshot.SchemaSourceOpenAPI {
		return cmpFirst(err, s.defineGoogle())
	}
	types, _, memberOf, err := snapshot.MergeOpenAPIGroup(s.snap)
	if err != nil {
		return err
	}
	for name, t := range types {
		m := memberOf[name]
		s.defs[m] = append(s.defs[m], definition{name: name, method: t.CreateMethod, createPath: t.CreatePath, readAt: t.ReadPath})
	}
	for m, defs := range s.defs {
		slices.SortFunc(defs, func(a, b definition) int { return strings.Compare(a.name, b.name) })
		spec, err := standin.Read(s.snap.Members[m].RawSpec)
		if err != nil {
			return fmt.Errorf("%s: %w", m, err)
		}
		s.apis[m] = standin.New(spec)
		for i, d := range defs {
			defs[i].twice = spec.Twin(d.createPath, d.readAt)
		}
	}
	return nil
}

func (s *Snapshot) defineGoogle() error {
	s.google, s.docs = map[string][]definition{}, map[string]*standin.Standin{}
	for _, name := range s.snap.MemberNamesByMode(snapshot.ModeResource) {
		m := s.snap.Members[name]
		types, _, err := snapshot.LoadDiscoveryDocMember(name, m)
		if err != nil {
			return err
		}
		spec, err := standin.ReadDiscovery(m.RawSpec)
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		s.docs[name] = standin.New(spec)
		for served, t := range types {
			s.google[name] = append(s.google[name], definition{name: served, method: t.Resource.CreateMethod, createPath: t.Resource.CreatePath, readAt: t.Resource.ReadPath})
		}
	}
	return nil
}

// serve passes a request on to the stand-in of its member.
func (s *Snapshot) serve(w http.ResponseWriter, req *http.Request) {
	member, _, _ := strings.Cut(strings.TrimPrefix(req.URL.Path, "/"), "/")
	var api http.Handler
	if one := s.apis[member]; one != nil {
		api = one
	} else if s.aws != nil {
		api = s.aws
	}
	if api == nil {
		http.Error(w, "no stand-in for "+member, http.StatusNotImplemented)
		return
	}
	http.StripPrefix("/"+member, api).ServeHTTP(w, req)
}

// Run takes the types through the circle, those of one member after another
// and the members at the same time.
func (s *Snapshot) Run(o Options) []Result {
	var mu sync.Mutex
	var all []Result
	var wg sync.WaitGroup
	slots := make(chan struct{}, 8)
	for m, defs := range s.defs {
		if s.aws != nil {
			// Each type has a stand-in of its own, so all of them go at once.
			// Most of the time goes by with waiting, because the provider asks
			// every five seconds whether a request is done.
			for _, d := range defs {
				if len(o.Only) > 0 && !slices.Contains(o.Only, d.name) {
					continue
				}
				wg.Go(func() {
					r := s.one(m, d, o)
					mu.Lock()
					all = append(all, r)
					mu.Unlock()
					if o.Then != nil {
						o.Then(m, d)
					}
				})
			}
			continue
		}
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			for _, d := range defs {
				if len(o.Only) > 0 && !slices.Contains(o.Only, d.name) {
					continue
				}
				r := s.one(m, d, o)
				mu.Lock()
				all = append(all, r)
				mu.Unlock()
				if o.Then != nil {
					o.Then(m, d)
				}
			}
		})
	}
	wg.Wait()
	if len(s.defs) == 0 {
		all = s.withoutClient(o)
	}
	slices.SortFunc(all, func(a, b Result) int { return strings.Compare(a.Type, b.Type) })
	return all
}

func (s *Snapshot) one(member string, d definition, o Options) Result {
	forgiven := o.Forgive[d.name]
	var a api
	if s.aws != nil {
		t := s.aws.Type(d.readAt)
		t.Reset()
		t.Forgive = forgiven
		a = t
	} else {
		one := s.apis[member]
		one.Reset()
		one.Forgive, one.Adopt, one.Spell = forgiven, adopted, snake
		a = one
	}
	// A type of AWS waits half a minute by itself, and a slow machine has
	// hundreds of them at once.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	r := &round{ctx: ctx, p: s.p, api: a, def: d, schema: s.p.schemas[d.name], forgiven: forgiven, full: o.Full}
	return r.run()
}

// Behind goes on where a type stops as if the reason weren't there, until it
// finishes. It returns every stop of each type, in the order in which they come
// up. A type is stuck if nothing can be put in the place of its last reason.
func (s *Snapshot) Behind() (stops map[string][]Result, stuck map[string]bool) {
	stops, stuck = map[string][]Result{}, map[string]bool{}
	o := Options{Forgive: map[string]map[standin.Reason]bool{}}
	for {
		var next []string
		for _, r := range s.Run(o) {
			had := o.Forgive[r.Type]
			if delete(stuck, r.Type); r.Step == Finished {
				continue
			}
			if had[r.Reason] {
				stuck[r.Type] = true
				continue
			}
			if had == nil {
				had = map[standin.Reason]bool{}
				o.Forgive[r.Type] = had
			}
			had[r.Reason] = true
			if r.Reason == NoAttribute {
				had[standin.Missing] = true
			}
			stops[r.Type] = append(stops[r.Type], r)
			next = append(next, r.Type)
		}
		if o.Only = next; len(next) == 0 {
			return stops, stuck
		}
	}
}

type noLog struct{}

func (noLog) Log() []standin.Exchange { return nil }

// withoutClient is for a provider that can't call its API at all: a create of
// each type, with nothing in it.
func (s *Snapshot) withoutClient(o Options) []Result {
	var all []Result
	for name, sch := range s.p.schemas {
		if len(o.Only) > 0 && !slices.Contains(o.Only, name) {
			continue
		}
		out := Result{Type: name, Step: Finished}
		plan, err := planned(sch, nil)
		if err == nil {
			_, err = s.p.apply(context.Background(), name, tftypes.NewValue(sch.object, nil), plan)
		}
		if err != nil {
			out.Step, out.Reason, out.Detail = Create, why(err, noLog{}), err.Error()
			// A type without a client fails at a create with another message:
			// it has no type to read the plan with. A read says what is wrong.
			if _, err := s.p.read(context.Background(), name, tftypes.NewValue(sch.object, nil)); err != nil && why(err, noLog{}) == NoClient {
				out.Reason, out.Detail = NoClient, out.Detail+". A read says: "+err.Error()
			}
		}
		all = append(all, out)
	}
	return all
}

// snake is how the provider writes a name. It is only for asking what would
// happen if names weren't a problem.
func snake(name string) string {
	var out strings.Builder
	low := false
	for _, r := range name {
		switch {
		case r == '-' || r == '.' || r == ' ':
			out.WriteByte('_')
			low = false
		case r >= 'A' && r <= 'Z':
			if low {
				out.WriteByte('_')
			}
			out.WriteRune(r + 'a' - 'A')
			low = false
		default:
			out.WriteRune(r)
			low = r >= 'a' && r <= 'z' || r >= '0' && r <= '9'
		}
	}
	return out.String()
}
