package circle

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/ubiquex/ubx-provider-dynamic/internal/published"
	"github.com/ubiquex/ubx-provider-dynamic/internal/standin"
)

var (
	update = flag.Bool("update", false, "write the result files again")
	behind = flag.String("behind", "", "a directory for the requests behind each result, and for every other reason that is in the way of a type")
)

// order is the steps, in the order in which a type gets to them.
var order = []Step{Create, Read, ReadAgain, Changing, ReadChanged, Delete, ReadDeleted, Finished}

// TestCircle takes every type of ubx's own providers through a create, two
// reads, a change, a read, a delete and a last read, against a stand-in for its
// API, and compares how far each one gets with testdata/<provider>.txt.
//
// That is with the smallest valid input. The types of AWS go through a second
// round with everything that a user can set, and with a change of everything
// that can be changed. It has a file of its own, aws-full.txt.
//
//	scripts/fetch-schemas.sh <dir>
//	UBX_SCHEMAS=<dir> go test ./internal/circle                      compares
//	UBX_SCHEMAS=<dir> go test ./internal/circle -update              writes the files
//	UBX_SCHEMAS=<dir> go test ./internal/circle -behind=<out>        says more
//	UBX_SCHEMAS=<dir> go test ./internal/circle -run Circle/github   takes one
func TestCircle(t *testing.T) {
	all := published.All()
	published.Dir(t, all[0].Name) // skips before anything is built

	binary := filepath.Join(t.TempDir(), "provider")
	if out, err := exec.Command("go", "build", "-o", binary, "github.com/ubiquex/ubx-provider-dynamic/cmd/ubx-provider-dynamic").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, one := range all {
		t.Run(one.Name, func(t *testing.T) {
			t.Parallel()
			s, err := Open(binary, published.Dir(t, one.Name))
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			checkOpen(t, s)
			checkTwice(t, s)
			checkSecrets(t, s, checkTally(t, s))
			checkLists(t, s)
			checkWho(t, s)
			var withTags, byName atomic.Int32
			got := s.Run(Options{Then: func(member string, def definition) {
				if what, ok := named[def.name]; ok {
					byName.Add(1)
					if err := what.try(s, member, def); err != nil {
						t.Errorf("%s: %v", def.name, err)
					}
				}
				if fixed := tagged[def.name]; fixed != "" {
					withTags.Add(1)
					if err := tags(s, def, fixed); err != nil {
						t.Errorf("%s with a tag: %v", def.name, err)
					}
				}
			}})
			if n := int(withTags.Load()); one.Name == "aws" && n != len(tagged) {
				t.Errorf("%d types were tried with a tag, and there are %d", n, len(tagged))
			}
			want := 0
			for name := range named {
				if strings.HasPrefix(name, one.Name+"_") {
					want++
				}
			}
			if n := int(byName.Load()); n != want {
				t.Errorf("%d of the named types were tried, and there are %d", n, want)
			}
			if *behind != "" {
				if err := tell(filepath.Join(*behind, one.Name+".txt"), got, s); err != nil {
					t.Fatal(err)
				}
			}
			check(t, s, one, one.Name+".txt", "", got)
			check(t, s, one, one.Name+"-full.txt", " with everything that can be set", s.Run(Options{Full: true}))
			for _, line := range s.p.broken {
				t.Error(line)
			}
			if err := unknownType(s.p); err != nil {
				t.Error(err)
			}
			n := s.p.refused
			t.Logf("%d changes were refused with nothing sent, %d by the API, and %d can be tried again", n[0], n[1], n[2])
			if n[0] < len(s.p.schemas) || n[1] < len(s.p.schemas) {
				t.Error("that is less than one of each for a type")
			}
		})
	}
}

// unknownType changes something of a type that the provider doesn't have.
func unknownType(p *provider) error {
	req := message("ApplyResourceChange.Request")
	set(req, "type_name", "nobody_has_this")
	_, err := p.call(context.Background(), "ApplyResourceChange", req)
	if says := new(refusal); !errors.As(err, &says) || !says.unsent {
		return fmt.Errorf("a type that isn't there: %v, without the mark for nothing was sent", err)
	}
	return nil
}

// check compares the results with a file, or writes it. how is what the header
// says about the round.
func check(t *testing.T, s *Snapshot, one published.Snapshot, name, how string, got []Result) {
	t.Helper()
	if len(got) != len(s.p.schemas) {
		t.Errorf("%s: %d types were tried, and the provider has %d", name, len(got), len(s.p.schemas))
	}
	for _, r := range got {
		if _, ok := Reasons[r.Reason]; !ok && r.Step != Finished {
			t.Errorf("%s stops at %s, and %q isn't one of the Reasons. %s", r.Type, r.Step, r.Reason, r.Detail)
		}
	}
	file := filepath.Join("testdata", name)
	if *update {
		if err := os.WriteFile(file, table(one, how, got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := readTable(file)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range compare(want, got) {
		t.Errorf("%s: %s", name, line)
	}
}

// tagged are types that go through the circle with a tag too, and for each a
// property that is fixed when it is created.
var tagged = map[string]string{"aws_vpc": "CidrBlock", "aws_s3_bucket": "BucketName", "aws_sqs_queue": "QueueName"}

// tags makes a type of AWS with a tag, changes the tag, takes it away and
// deletes the thing. On the way it tries to change what is fixed.
func tags(s *Snapshot, def definition, fixed string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	name, aws := def.name, s.aws.Type(def.readAt)
	aws.Reset()
	r := &round{ctx: ctx, p: s.p, api: aws, def: def, schema: s.p.schemas[name]}
	in, err := aws.Smallest("", "", "")
	if err != nil {
		return err
	}
	tag := func(v string) any { return []any{map[string]any{"Key": "team", "Value": v}} }
	in.Body["Tags"] = tag("a")
	written, stopped := r.write(in)
	if stopped {
		return errors.New(r.out.Detail)
	}
	next, err := planned(r.schema, written)
	if err != nil {
		return err
	}
	null := tftypes.NewValue(r.schema.object, nil)
	state := null
	for _, want := range []any{tag("a"), tag("b"), nil} {
		if !state.IsNull() {
			if next, err = with(state, []string{"Tags"}, want); err != nil {
				return err
			}
		} else {
			// AWS has a key for this, so the provider asks again, and there is one.
			aws.Losing()
		}
		if state, err = s.p.apply(ctx, name, state, next); err != nil {
			return err
		}
		if state, err = s.p.read(ctx, name, state); err != nil {
			return err
		}
		has, _ := valueAt(state, []string{"Tags"})
		seen, _ := aws.Seen()
		if there := seen.(map[string]any)["Tags"]; !same(plain(has), want) || !same(there, want) {
			return fmt.Errorf("the tags were to be %v. AWS has %v, and the state has %v", want, there, plain(has))
		}
	}

	if n := aws.Makes(); n != 1 {
		return fmt.Errorf("the answer to the create was lost, and there are %d now", n)
	}

	asked := len(aws.Log())
	if next, err = with(state, []string{fixed}, "another"); err != nil {
		return err
	}
	if _, err := s.p.apply(ctx, name, state, next); err == nil || !strings.Contains(err.Error(), "fixed at creation") {
		return fmt.Errorf("a change of %s wasn't refused as fixed: %v", fixed, err)
	}
	if n := len(aws.Log()) - asked; n > 0 {
		return fmt.Errorf("a change of %s was refused, and %d requests were sent", fixed, n)
	}

	if _, err := s.p.apply(ctx, name, state, null); err != nil {
		return err
	}
	if state, err = s.p.read(ctx, name, state); err != nil || !state.IsNull() {
		return fmt.Errorf("it is still there after the delete: %v", err)
	}
	return nil
}

// table is the result file: a line for each type, with the step that it stops
// at and the reason.
func table(one published.Snapshot, how string, results []Result) []byte {
	var out bytes.Buffer
	finished, fixed := 0, 0
	for _, r := range results {
		if r.Step == Finished {
			finished++
		}
		if r.Reason == NoChange || r.Reason == NothingToChange {
			fixed++
		}
	}
	fmt.Fprintf(&out, "# %s%s: %d types, %d finish the circle, and %d more work without a change\n", one, how, len(results), finished, fixed)
	fmt.Fprintf(&out, "# type, the step it stops at, and why (Reasons in circle.go). go test ./internal/circle -update writes this file.\n")
	for _, r := range results {
		fmt.Fprintln(&out, strings.TrimRight(fmt.Sprintf("%s\t%s\t%s", r.Type, r.Step, r.Reason), "\t"))
	}
	return out.Bytes()
}

func readTable(file string) (map[string]Result, error) {
	raw, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	out := map[string]Result{}
	for lines := bufio.NewScanner(bytes.NewReader(raw)); lines.Scan(); {
		if strings.HasPrefix(lines.Text(), "#") {
			continue
		}
		f := append(strings.Split(lines.Text(), "\t"), "")
		if len(f) < 3 {
			return nil, fmt.Errorf("%s: %q isn't a result", file, lines.Text())
		}
		out[f[0]] = Result{Type: f[0], Step: Step(f[1]), Reason: standin.Reason(f[2])}
	}
	return out, nil
}

// compare says what isn't as the file has it, the worst first.
func compare(want map[string]Result, got []Result) []string {
	const again = "Call the test with -update."
	at := func(r Result) string {
		if r.Step == Finished {
			return "finished"
		}
		return fmt.Sprintf("%s (%s)", r.Step, r.Reason)
	}
	var worse, other []string
	seen := map[string]bool{}
	for _, r := range got {
		seen[r.Type] = true
		had, ok := want[r.Type]
		switch by := cmp.Compare(slices.Index(order, r.Step), slices.Index(order, had.Step)); {
		case !ok:
			other = append(other, fmt.Sprintf("%s is new and gets to %s. %s", r.Type, at(r), again))
		case by < 0:
			worse = append(worse, fmt.Sprintf("%s got worse: it was %s, and now it is %s. %s", r.Type, at(had), at(r), r.Detail))
		case by > 0:
			other = append(other, fmt.Sprintf("%s got better: it was %s, and now it is %s. %s", r.Type, at(had), at(r), again))
		case r.Reason != had.Reason:
			other = append(other, fmt.Sprintf("%s stops for another reason: it was %s, and now it is %s. If that is right, call the test with -update. %s", r.Type, at(had), at(r), r.Detail))
		}
	}
	for name := range want {
		if !seen[name] {
			worse = append(worse, fmt.Sprintf("%s got worse: the provider doesn't have it any more", name))
		}
	}
	slices.Sort(worse)
	return append(worse, other...)
}

func TestCompare(t *testing.T) {
	want := map[string]Result{
		"a": {Step: Finished}, "b": {Step: Read, Reason: standin.ID}, "c": {Step: Create, Reason: standin.ID},
		"d": {Step: Create, Reason: standin.ID}, "e": {Step: Finished},
	}
	got := []Result{
		{Type: "a", Step: Delete, Reason: Lost}, {Type: "b", Step: Create, Reason: standin.ID},
		{Type: "c", Step: Finished}, {Type: "d", Step: Create, Reason: standin.Null}, {Type: "f", Step: Finished},
	}
	lines := compare(want, got)
	for i, start := range []string{"a got worse", "b got worse", "e got worse", "c got better", "d stops for another reason", "f is new"} {
		if i >= len(lines) || !strings.HasPrefix(lines[i], start) {
			t.Fatalf("line %d isn't %q: %q", i, start, lines)
		}
	}
	if len(lines) != 6 {
		t.Errorf("%d lines: %q", len(lines), lines)
	}
}

// tell writes what doesn't go into the result file: the request that a type
// stopped with, how much of an answer is lost, and the reasons after the first.
func tell(file string, results []Result, s *Snapshot) error {
	stops, stuck := s.Behind()
	var out bytes.Buffer
	for _, r := range results {
		fmt.Fprintf(&out, "%s\t%s\t%s\t%d of %d values lost\t%s\n", r.Type, r.Step, r.Reason, r.Unshown, r.Values, r.Detail)
		var all []string
		for _, stop := range stops[r.Type] {
			all = append(all, string(stop.Reason))
		}
		end := "then it finishes"
		if stuck[r.Type] {
			end = "and nothing can be put in the place of the last one"
		}
		if len(all) > 0 {
			fmt.Fprintf(&out, "\tall\t%s\t%s\n", strings.Join(all, " "), end)
		}
		for _, stop := range stops[r.Type] {
			fmt.Fprintf(&out, "\t%s\t%s\t%s\n", stop.Reason, stop.Step, stop.Detail)
		}
	}
	return os.WriteFile(file, out.Bytes(), 0o644)
}
