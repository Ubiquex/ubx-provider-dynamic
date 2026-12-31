package circle

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ubiquex/ubx-provider-dynamic/internal/cloudformation"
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
	// region is the one that every request to AWS has to go to.
	region atomic.Value
	p      *provider
	srv    *httptest.Server
	dir    string
}

// Said are the settings that every provider gets here, all of them made up, and
// Another is a second value for the ones that something new is made with.
var (
	Said = map[string]map[string]string{
		"aws":        {"region": "eu-central-1"},
		"azure":      {"subscription_id": "11111111-1111-1111-1111-111111111111"},
		"google":     {"project": "projects/made-up-project"},
		"cloudflare": {"account_id": "0123456789abcdef0123456789abcdef"},
		"github":     {"owner": "made-up-owner"},
		"kubernetes": {"server": "https://kubernetes.example.invalid", "namespace": "made-up-namespace"},
	}
	Another = map[string]string{
		"region": "us-west-2", "subscription_id": "22222222-2222-2222-2222-222222222222", "project": "another-project",
		"account_id": "fedcba9876543210fedcba9876543210", "owner": "another-owner", "namespace": "another-namespace",
	}
)

// Open copies the snapshot at dir with the address of a stand-in in it and no
// login, and starts the binary on the copy with the settings that are Said.
//
// The members of a published snapshot say where the API is and which login it
// takes (base_url and auth), and its manifest which hosts that can be (talks_to).
// Nothing else of the copy differs. TestPlace goes to the addresses as they are.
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
			s.p, err = start(binary, s.name, s.dir, Said[s.name])
		}
		errs <- err
	})
	wg.Go(func() { errs <- s.define() })
	wg.Wait()
	if err := cmpFirst(<-errs, <-errs); err != nil {
		s.Close()
		return nil, err
	}
	apis := map[string]logged{}
	for member, defs := range s.defs {
		for _, d := range defs {
			if s.aws != nil {
				apis[d.name] = s.aws.Type(d.readAt)
			} else {
				apis[d.name] = s.apis[member]
			}
		}
	}
	s.p.log = func(typeName string) []standin.Exchange { return apis[typeName].Log() }
	if s.aws == nil { // the provider asks AWS only every five seconds
		s.p.patience = time.Minute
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
			if name == "manifest.json" {
				if raw, err = declare(raw, "localhost"); err != nil {
					return err
				}
			}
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
		to := s.srv.URL + "/" + name
		if s.name == "aws" {
			to += "/{region}" // it is in the name of the host otherwise
		}
		m["base_url"], _ = json.Marshal(to)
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

// declare is a manifest that has these hosts in its talks_to, and no others.
func declare(manifest []byte, hosts ...string) ([]byte, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(manifest, &m); err != nil {
		return nil, err
	}
	var err error
	if m["needs"], err = json.Marshal(snapshot.Needs{TalksTo: hosts}); err != nil {
		return nil, err
	}
	return json.Marshal(m)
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
				s.defs[name] = append(s.defs[name], definition{name: served, readAt: t.TypeName, identity: t.IdentityAttrs(), stands: s.stands(map[string]string{cloudformation.Region: "region"})})
			}
			s.aws, err = standin.NewCloudControl(m.RawSpec)
			return err
		}
	}
	types, _, memberOf, err := snapshot.MergeOpenAPIGroup(s.snap)
	if err != nil {
		return err
	}
	for name, t := range types {
		m := memberOf[name]
		s.defs[m] = append(s.defs[m], definition{name: name, method: t.CreateMethod, createPath: t.CreatePath, readAt: t.ReadPath, identity: t.IdentityAttrs(), stands: s.stands(t.Stands())})
	}
	for m, defs := range s.defs {
		slices.SortFunc(defs, func(a, b definition) int { return strings.Compare(a.name, b.name) })
		read := standin.Read
		if s.snap.Members[m].SchemaSource == snapshot.SchemaSourceDiscoveryDoc {
			read = standin.ReadDiscovery
		}
		spec, err := read(s.snap.Members[m].RawSpec)
		if err != nil {
			return fmt.Errorf("%s: %w", m, err)
		}
		s.apis[m] = standin.New(spec)
	}
	return nil
}

// stands are the attributes that a type can be made without, with what they are
// then.
func (s *Snapshot) stands(settings map[string]string) []stand {
	var out []stand
	for attr, setting := range settings {
		out = append(out, stand{strings.Split(attr, "."), strings.TrimPrefix(Said[s.name][setting], "projects/"), Another[setting]})
	}
	slices.SortFunc(out, func(a, b stand) int { return slices.Compare(a.at, b.at) })
	return out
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
	before := "/" + member
	if s.aws != nil {
		region := s.region.Load().(string)
		if before += "/" + region; !strings.HasPrefix(req.URL.Path+"/", before+"/") {
			http.Error(w, `{"__type":"UnrecognizedClientException","message":"`+req.URL.Path+` isn't in `+region+`"}`, http.StatusBadRequest)
			return
		}
	}
	http.StripPrefix(before, api).ServeHTTP(w, req)
}

// Run takes the types through the circle, those of one member after another
// and the members at the same time.
func (s *Snapshot) Run(o Options) []Result {
	if s.region.Store(Said["aws"]["region"]); o.Full {
		s.region.Store(Another["region"])
	}
	var mu sync.Mutex
	var all []Result
	var wg sync.WaitGroup
	slots := make(chan struct{}, 8)
	// The one with the most types goes first, so that nothing waits for it at the end.
	members := slices.SortedFunc(maps.Keys(s.defs), func(a, b string) int {
		return cmp.Or(len(s.defs[b])-len(s.defs[a]), strings.Compare(a, b))
	})
	for _, m := range members {
		defs := s.defs[m]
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
		slots <- struct{}{}
		wg.Go(func() {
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
		if one.Login = Said[s.name]["owner"]; o.Full {
			one.Login = Another["owner"]
		}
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
