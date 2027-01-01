package circle

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"google.golang.org/grpc/status"

	"github.com/ubiquex/ubx-provider-dynamic/internal/standin"
)

// startTimeout is long because a binary reads its whole snapshot first, and
// the one of AWS is 200 MB.
const startTimeout = 5 * time.Minute

// Step is how far a type got: the step that it stopped at.
type Step string

const (
	Create      Step = "create"
	Read        Step = "read"
	ReadAgain   Step = "read_again"
	Changing    Step = "change"
	ReadChanged Step = "read_changed"
	Delete      Step = "delete"
	ReadDeleted Step = "read_deleted"
	Finished    Step = "finished"
)

// Reasons is the fixed list of why a type stops, with what each one means. A
// result with another reason fails the test.
var Reasons = map[standin.Reason]string{
	NoClient:         "the provider has no way to call this API",
	standin.ID:       "the schema asks for an ID that only the API can give, or nothing takes it out of the answer",
	standin.Gone:     "the provider asks for it under another ID than the one that the API gave",
	IDUnsaid:         "the API gives the ID, and the spec doesn't say where in the answer it is",
	standin.Wrapper:  "the answer has the thing inside another object, and the provider looks for it at the top",
	standin.Names:    "the provider sends or looks for a property under another name (vm_size for vmSize)",
	standin.Query:    "a query parameter is required and not sent",
	standin.Header:   "a header is required and not sent",
	standin.Media:    "the body is sent with a type that the API doesn't take",
	standin.NoBody:   "a body is required and not sent",
	standin.Null:     "a nested property that nobody set is sent as null, and the API has no null there",
	standin.Unknown:  "the body has a property that the API doesn't have there",
	standin.Missing:  "the body lacks a property that the API requires",
	standin.Value:    "the body has a value of the wrong kind",
	standin.Path:     "the path that is called isn't one of the API",
	standin.Unsent:   "the provider takes a property for one that only the API sets, and leaves it out of the request",
	standin.ReadOnly: "the body has a property that only the API sets",
	standin.Fixed:    "the change has another value for a property that only a create can set",
	standin.Waiting:  "the API goes on after its answer, and the provider doesn't wait",
	standin.Other:    "the operation that the provider takes for the create makes something else than what it reads",
	standin.NoAnswer: "the API answers a write with no body, and the provider needs one",
	AnswerKind:       "the answer has a value of another kind than the schema",
	NoAttribute:      "the schema has no place for a property that the API requires",
	Needless:         "the schema requires an attribute that the API doesn't",
	Taken:            "a create with a PUT on an address where something is already isn't refused",
	Unadopted:        "a read with nothing but what identifies it doesn't find it, or shows something else",
	Twice:            "after the answer to a create was lost, there are two things, or the provider says that it knows how it ended",
	Lost:             "a value that was sent is in the answer of the API and not in the state",
	Unstood:          "what a setting stands for isn't in the state, or a change of it isn't one that makes the thing again",
	NoChange:         "the API has no operation to change it",
	Apart:            "no single request of the API can say all of the changes, and ubx refuses them with nothing sent",
	Accepted:         "a change that the API can't make isn't refused",
	Told:             "the state has what kubectl apply wrote into its annotation, with the data of a Secret in it",
	Disturbed:        "something else in a policy isn't as it was after a member was put in and taken out",
	Kept:             "the API takes a request to take a value out and still shows it, and the provider says that nothing happened",
	NothingToChange:  "the API has an operation to change it, and nothing in it that ubx could change: it takes nothing that it shows, or wants something that nobody knows",
}

const (
	NoClient        standin.Reason = "no_client"
	IDUnsaid        standin.Reason = "id_unsaid"
	AnswerKind      standin.Reason = "answer_kind"
	NoAttribute     standin.Reason = "no_attribute"
	Needless        standin.Reason = "needless"
	Taken           standin.Reason = "taken"
	Accepted        standin.Reason = "accepted"
	Apart           standin.Reason = "apart"
	Lost            standin.Reason = "lost"
	Twice           standin.Reason = "twice"
	Unadopted       standin.Reason = "unadopted"
	Unstood         standin.Reason = "unstood"
	NoChange        standin.Reason = "no_change"
	NothingToChange standin.Reason = "nothing_to_change"
	Told            standin.Reason = "told"
	Disturbed       standin.Reason = "disturbed"
	Kept            standin.Reason = "kept"
	unclear         standin.Reason = "unclear"
)

// Result is how far one type gets.
type Result struct {
	Type   string
	Step   Step
	Reason standin.Reason
	// Detail is for people: the request that was sent and what the API wants.
	Detail string
	// Unshown is how many values of the first read's answer the state doesn't
	// have, out of Values. It says what a type loses that finishes.
	Unshown, Values int
}

// definition is what the provider says a type is made of. The stand-in decides
// whether that is right.
type definition struct {
	name                       string
	method, createPath, readAt string
	// identity are the attributes that ubx finds one with, with a dot before one
	// that is inside another, as identity.json has them.
	identity []string
	// stands are the attributes that can be left out, because a setting has the
	// value.
	stands []stand
}

// stand is such an attribute, with the value of the setting and another one.
type stand struct {
	at            []string
	said, another string
}

// logged is a stand-in that says what was asked.
type logged interface {
	Log() []standin.Exchange
}

// api is a stand-in as the circle needs it.
type api interface {
	logged
	Smallest(method, create, read string) (standin.Input, error)
	Fullest(method, create, read string) (standin.Input, error)
	Changes(read string, in standin.Input) ([]standin.Change, standin.Reason)
	Shows(standin.Change) bool
	Seen() (answer any, wrapper []string)
	Adopting(param string)
	Reset()
	Losing()
	Makes() int
	Deny(standin.Deny)
}

// round is one type on its way.
type round struct {
	ctx      context.Context
	p        *provider
	api      api
	def      definition
	schema   schema
	forgiven map[standin.Reason]bool
	// elsewhere is that the create makes nothing at the path of the read.
	elsewhere bool
	full      bool // Options.Full
	in        standin.Input
	out       Result
}

// adopted is the ID that a client makes up when the ID is forgiven.
const adopted = "1001"

func (r *round) stop(step Step, reason standin.Reason, format string, args ...any) Result {
	// If the create makes something else, that is the reason, and whatever
	// went wrong on the way isn't.
	if r.elsewhere && (step == Create || step == Read) {
		reason = standin.Other
		format, args = "%s %s makes nothing that is read at %s. "+format, append([]any{r.def.method, r.def.createPath, r.def.readAt}, args...)
	}
	r.out.Step, r.out.Reason = step, reason
	r.out.Detail = strings.Join(strings.Fields(fmt.Sprintf(format, args...)), " ") // on one line
	return r.out
}

// failed turns an error of the provider into a reason. The stand-in knows best
// why it refused. The rest is what the provider says itself.
func (r *round) failed(step Step, err error) Result {
	reason, text := why(err, r.api), says(err, r.api)
	if reason == standin.Missing && step == Create {
		for name := range r.in.Body {
			if strings.Contains(text, " "+name+" is required") {
				reason = standin.Unsent // the user wrote it
			}
		}
	}
	return r.stop(step, reason, "%s", text)
}

func why(err error, a logged) standin.Reason {
	log := a.Log()
	if n := len(log); n > 0 && log[n-1].Status >= 400 {
		return log[n-1].Reason
	}
	for _, known := range []struct {
		text   string
		reason standin.Reason
	}{
		{"no real, resolvable execution config", NoClient},
		{"API response had no body", standin.NoAnswer},
		{"decode API response", AnswerKind},
		{"decode CCAPI response", AnswerKind},
		{"decode create response", AnswerKind},
		{"decode update response", AnswerKind},
		{"requires the query parameter", standin.Query},
		{"no update operation", NoChange},
		{"fixed at creation", standin.Fixed},
		{"no request to change", Apart},
		{"not taken out", Kept},
		{"value is null", standin.ID},
		{"value is not known", standin.ID},
	} {
		if strings.Contains(err.Error(), known.text) {
			return known.reason
		}
	}
	return unclear
}

// lastWrite is the last request that wasn't a question.
func lastWrite(log []standin.Exchange) standin.Exchange {
	for _, e := range slices.Backward(log) {
		if e.Method != "GET" {
			return e
		}
	}
	return standin.Exchange{}
}

func says(err error, a logged) string {
	if log := a.Log(); len(log) > 0 {
		last := log[len(log)-1]
		if last.Status >= 400 {
			return last.String()
		}
		return fmt.Sprintf("%v (after %s, answered %s)", err, last, last.Answer)
	}
	return err.Error()
}

// go through the circle.
func (r *round) run() Result {
	r.out.Type = r.def.name
	input := r.api.Smallest
	if r.full {
		input = r.api.Fullest
	}
	in, err := input(r.def.method, r.def.createPath, r.def.readAt)
	if err != nil {
		return r.stop(Create, unclear, "%v", err)
	}
	r.in, r.elsewhere = in, !in.Made
	r.api.Adopting(in.Param)
	if g, ok := r.api.(guarding); ok && g.Guarded(r.def.readAt) {
		return r.member(g)
	}
	null := tftypes.NewValue(r.schema.object, nil)

	written, stopped := r.write(in)
	if stopped {
		return r.out
	}
	plan, err := planned(r.schema, written)
	for range 100 {
		var p problem
		if !r.forgiven[NoAttribute] || !errors.As(err, &p) || !drop(written, p.path) {
			break
		}
		plan, err = planned(r.schema, written)
	}
	if err != nil {
		return r.stop(Create, NoAttribute, "%v", err)
	}
	if _, slow := r.api.(*standin.Controlled); !slow && !r.forgiven[Twice] {
		if n, err := r.lose(plan); n > 1 || n == 1 && !unknown(err) && (r.def.method != "PUT" && !in.Again || err != nil) {
			return r.stop(Create, Twice, "the answer to %s %s was lost, and there are %d now. The provider says %v", r.def.method, r.def.createPath, n, err)
		}
	}
	if !r.full {
		r.refusedCreates(plan)
	}
	made, err := r.p.apply(r.ctx, r.def.name, null, plan)
	if err != nil {
		return r.failed(Create, err)
	}

	first, stopped := r.look(Read, made)
	if stopped {
		return r.out
	}
	if wrong := r.stood(first); wrong != "" {
		return r.stop(Read, Unstood, "%s", wrong)
	}
	for _, sent := range leaves(in.Body, nil) {
		if _, ok := attrPath(first, sent.Path); !ok && r.forgiven[NoAttribute] {
			continue
		}
		if r.hides(sent.Path) && !r.has(first, sent) {
			return r.stop(Read, Lost, "%s was sent and isn't in the state, and no answer has it", strings.Join(sent.Path, "."))
		}
		if r.api.Shows(sent) && !r.has(first, sent) && !r.forgiven[Lost] {
			return r.missing(Read, first, sent)
		}
	}
	answer, place := r.api.Seen()
	if !r.forgiven[standin.Wrapper] {
		answer = under(answer, place)
	}
	r.count(answer, first)

	second, stopped := r.look(ReadAgain, first)
	if stopped {
		return r.out
	}
	if !first.Equal(second) {
		return r.stop(ReadAgain, Lost, "a second read isn't the same as the first")
	}
	if !r.forgiven[Unadopted] && r.adopt(first) {
		return r.out
	}
	if given := r.in.Giver == standin.ByAPI || r.in.Giver == standin.Unsaid; r.def.method == "PUT" && !given && !r.forgiven[Taken] {
		// Somebody else makes the same thing. If the API gives the ID, that is
		// another one.
		had := writes(r.api.Log())
		_, err := r.p.apply(r.ctx, r.def.name, null, plan)
		if n := writes(r.api.Log()) - had; n > 0 || err == nil || !strings.Contains(err.Error(), "adopt it") {
			return r.stop(ReadAgain, Taken, "a second create sent %d writes and says: %v", n, err)
		}
		if again, stopped := r.look(ReadAgain, second); stopped || !again.Equal(second) {
			return r.stop(ReadAgain, Taken, "after a second create, a read isn't the same as before")
		}
	}

	state := second
	if !r.full {
		r.refusedChanges(second)
		if state, stopped = r.look(ReadAgain, second); stopped {
			return r.out
		}
	}
	changes, reason := r.api.Changes(r.def.readAt, in)
	switch {
	case reason == standin.Path && !r.forgiven[NoChange]:
		if stopped := r.unchanged(second, NoChange); stopped {
			return r.out
		}
		return r.stop(Changing, NoChange, "the API has nothing to change %s with", r.def.readAt)
	case reason == standin.Missing && !r.forgiven[NothingToChange]:
		if stopped := r.unchanged(second, NothingToChange); stopped {
			return r.out
		}
		return r.stop(Changing, NothingToChange, "nothing that a change of %s takes is in the answer", r.def.readAt)
	case reason == "":
		change, next, err := r.pick(second, changes)
		also := []standin.Change{}
		if r.full && err == nil {
			for _, c := range changes {
				if n, err := with(next, c.Path, c.Value); err == nil && c.Path[0] != change.Path[0] {
					also, next = append(also, c), n
				}
			}
		}
		if err != nil && r.forgiven[NoAttribute] {
			break
		}
		if err != nil {
			return r.stop(Changing, NoAttribute, "%v", err)
		}
		changed, err := r.p.apply(r.ctx, r.def.name, second, next)
		if err != nil {
			return r.failed(Changing, err)
		}
		if state, stopped = r.look(ReadChanged, changed); stopped {
			return r.out
		}
		if !r.api.Shows(change) {
			log := r.api.Log()
			if last := log[len(log)-1]; last.Reason == standin.Waiting {
				return r.stop(ReadChanged, standin.Waiting, "%s", last)
			}
			sent := lastWrite(log)
			reason := standin.Reason(Lost)
			if a, ok := attrPath(second, change.Path); ok && a != strings.Join(change.Path, ".") {
				reason = standin.Names
			}
			return r.stop(ReadChanged, reason, "%s was to become %v, and it didn't: %s", strings.Join(change.Path, "."), change.Value, sent)
		}
		for _, sent := range leaves(in.Body, nil) {
			if r.hides(sent.Path) && !r.has(state, sent) && !slices.ContainsFunc(append(also, change), func(c standin.Change) bool { return slices.Equal(c.Path, sent.Path) }) {
				return r.stop(ReadChanged, Lost, "%s is no longer in the state after a change of something else, and no answer has it", strings.Join(sent.Path, "."))
			}
		}
		for _, c := range append(also, change) {
			if !r.has(state, c) {
				return r.missing(ReadChanged, state, c)
			}
		}
	}

	if r.remove(state) {
		return r.out
	}
	return r.stop(Finished, "", "")
}

// lose makes a thing whose answer is lost, and says how many there are then. A
// PUT makes the same one again, and can know that it is there.
func (r *round) lose(plan tftypes.Value) (int, error) {
	r.api.Losing()
	_, err := r.p.apply(r.ctx, r.def.name, tftypes.NewValue(r.schema.object, nil), plan)
	n := r.api.Makes()
	r.api.Reset()
	return n, err
}

// unknown is that the provider gives back no diagnostic and no state, which is
// how the engine hears that nobody knows how something ended.
func unknown(err error) bool {
	_, ok := status.FromError(err)
	return err != nil && ok
}

// adopt reads the thing with what identifies it and nothing else, which is all
// that ubx has when it takes over what somebody else has made.
func (r *round) adopt(state tftypes.Value) (stopped bool) {
	all := map[string]tftypes.Value{}
	only, err := r.only(state)
	if err == nil {
		err = state.As(&all)
	}
	if err != nil {
		r.stop(ReadAgain, unclear, "%v", err)
		return true
	}
	got, err := r.p.read(r.ctx, r.def.name, only)
	adopted := map[string]tftypes.Value{}
	if err == nil {
		err = got.As(&adopted)
	}
	if err != nil || got.IsNull() {
		r.stop(ReadAgain, Unadopted, "with %s alone, a read says %v", strings.Join(r.def.identity, ", "), err)
		return true
	}
	for _, name := range slices.Sorted(keys(all)) {
		if at := other(name, r.still(name, all[name]), r.still(name, adopted[name])); at != "" && !r.hidesIn(name) {
			r.stop(ReadAgain, Unadopted, "with %s alone, a read shows another %s", strings.Join(r.def.identity, ", "), at)
			return true
		}
	}
	if r.full {
		// Everything that is set has secrets in it too. The provider leaves them
		// out, and the stand-in shows them, because the spec does.
		return false
	}
	answer, place := r.api.Seen()
	for _, sent := range leaves(r.in.Body, nil) {
		v, ok := valueAt(got, sent.Path)
		if shows(under(under(answer, place), sent.Path), sent.Value) && r.has(state, sent) && (!ok || plain(v) == nil) {
			r.stop(ReadAgain, Unadopted, "with %s alone, a read doesn't show %s", strings.Join(r.def.identity, ", "), strings.Join(sent.Path, "."))
			return true
		}
	}
	return false
}

func (r *round) kubernetes() bool { return strings.HasPrefix(r.def.name, "kubernetes_") }

// still is the value of an attribute without what the stand-in for Kubernetes
// changes by itself. A read that knows the state repeats that, and one that knows
// nothing has the one of now.
func (r *round) still(name string, v tftypes.Value) any {
	out := plain(v)
	if !r.kubernetes() {
		return out
	}
	if name == "status" {
		return nil
	}
	if meta, ok := out.(map[string]any); ok && name == "metadata" {
		for _, moves := range []string{"resource_version", "managed_fields", "generation"} {
			delete(meta, moves)
		}
	}
	return out
}

// only is a state with what identifies the thing and nothing else.
func (r *round) only(state tftypes.Value) (tftypes.Value, error) {
	none := map[string]tftypes.Value{}
	for name, t := range state.Type().(tftypes.Object).AttributeTypes {
		none[name] = tftypes.NewValue(t, nil)
	}
	only := tftypes.NewValue(state.Type(), none)
	for _, attr := range r.def.identity {
		path := strings.Split(attr, ".")
		v, ok := valueAt(state, path)
		if !ok {
			return only, fmt.Errorf("the state has no %s", attr)
		}
		var err error
		if only, err = with(only, path, plain(v)); err != nil {
			return only, err
		}
	}
	return only, nil
}

// shows says whether an answer has what was sent under its name. If it has an
// object there instead, that has to have the value in it, like a region its slug.
func shows(answer, sent any) bool {
	in, isObject := answer.(map[string]any)
	if _, wasObject := sent.(map[string]any); wasObject || !isObject {
		return answer != nil && isObject == wasObject
	}
	return slices.ContainsFunc(leaves(in, nil), func(l standin.Change) bool { return reflect.DeepEqual(l.Value, sent) })
}

// other is where a state has another value than one that is known, or "". What
// the API never shows is in the one and not in the other.
func other(at string, was, is any) string {
	if is == nil {
		return ""
	}
	if a, ok := was.(map[string]any); ok {
		b, _ := is.(map[string]any)
		for _, name := range slices.Sorted(keys(b)) {
			if in := other(at+"."+name, a[name], b[name]); in != "" {
				return in
			}
		}
		return ""
	}
	if a, ok := was.([]any); ok {
		b, _ := is.([]any)
		if len(a) != len(b) {
			return at
		}
		for i := range a {
			if in := other(fmt.Sprintf("%s[%d]", at, i), a[i], b[i]); in != "" {
				return in
			}
		}
		return ""
	}
	if !reflect.DeepEqual(was, is) {
		return at
	}
	return ""
}

// under is what an answer has at a path.
func under(answer any, path []string) any {
	for _, name := range path {
		m, _ := answer.(map[string]any)
		answer = m[name]
	}
	return answer
}

// hidesIn is that something in a top level attribute is never shown.
func (r *round) hidesIn(attribute string) bool {
	return slices.ContainsFunc(leaves(r.in.Body, nil), func(sent standin.Change) bool {
		a, _ := attrFor(r.schema.object.AttributeTypes, sent.Path[0])
		return a == attribute && r.hides(sent.Path)
	})
}

// unchanged is the end of the circle for a type without a change to see: a
// change of what the user wrote is refused with nothing sent, or the API takes
// it and never shows it, or says itself what is wrong with it. And the delete
// works.
func (r *round) unchanged(state tftypes.Value, reason standin.Reason) (stopped bool) {
	for _, sent := range leaves(r.in.Body, nil) {
		var other any
		switch v := sent.Value.(type) {
		case string:
			other = v + "2"
		case bool:
			other = !v
		case json.Number:
			other = json.Number(v.String() + "1")
		default:
			continue
		}
		next, err := with(state, sent.Path, other)
		if err != nil {
			continue
		}
		before := writes(r.api.Log())
		after, err := r.p.apply(r.ctx, r.def.name, state, next)
		n := writes(r.api.Log()) - before
		if err == nil && n == 0 || reason != NothingToChange && n > 0 {
			r.stop(Changing, Accepted, "a change of %s has the answer %v after %d writes", strings.Join(sent.Path, "."), err, n)
			return true
		}
		if err == nil {
			state = after
		}
	}
	return r.remove(state)
}

// remove is the last part of the circle.
func (r *round) remove(state tftypes.Value) (stopped bool) {
	if _, err := r.p.apply(r.ctx, r.def.name, state, tftypes.NewValue(r.schema.object, nil)); err != nil {
		r.failed(Delete, err)
		return true
	}
	gone, err := r.p.read(r.ctx, r.def.name, state)
	if err != nil {
		r.failed(ReadDeleted, err)
		return true
	}
	if !gone.IsNull() {
		log := r.api.Log()
		last := log[len(log)-1]
		reason := standin.Reason(Lost)
		if last.Reason == standin.Waiting {
			reason = standin.Waiting
		}
		r.stop(ReadDeleted, reason, "it is still there: %s", last)
		return true
	}
	return false
}

func writes(log []standin.Exchange) (n int) {
	for _, e := range log {
		if e.Writes() {
			n++
		}
	}
	return n
}

// pick is the first change that the schema has an attribute for, and the state
// with it.
func (r *round) pick(state tftypes.Value, changes []standin.Change) (standin.Change, tftypes.Value, error) {
	var first error
	for _, c := range changes {
		next, err := with(state, c.Path, c.Value)
		if err == nil {
			return c, next, nil
		}
		if first == nil {
			first = err
		}
	}
	return standin.Change{}, tftypes.Value{}, first
}

// write is what the user has to write for the create: the smallest body and
// the values for the paths, by the name of the attribute.
func (r *round) write(in standin.Input) (map[string]any, bool) {
	types := r.schema.object.AttributeTypes
	out := map[string]any{}
	for _, name := range slices.Sorted(keys(in.Body)) {
		v := in.Body[name]
		a, ok := attrFor(types, name)
		if !ok && r.forgiven[NoAttribute] {
			continue
		}
		if !ok {
			r.stop(Create, NoAttribute, "the schema has no attribute for %s", name)
			return nil, true
		}
		out[a] = v
	}
	attrs := map[string]string{} // the parameter by its attribute
	for _, p := range append(slices.Sorted(keys(in.Path)), in.Param) {
		a := pathAttribute(types, p)
		if a == "" && p != in.Param {
			a, _ = attrFor(types, p) // a parameter of a query, like parentId
		}
		if attrs[a] = p; a == "" {
			continue
		}
		if v, ok := in.Path[p]; ok && out[a] == nil {
			out[a] = v
		}
		if p == in.Param && in.Giver == standin.ByAPI && !r.forgiven[standin.ID] {
			delete(out, a) // the provider leaves the ID to the API, also where a create would take one
		}
	}
	for _, a := range r.schema.attributes {
		if _, ok := out[a.name]; ok || !a.required {
			continue
		}
		switch {
		case (attrs[a.name] != in.Param || attrs[a.name] == "") && r.forgiven[Needless]:
			out[a.name] = standInFor(a.typ)
			continue
		case attrs[a.name] != in.Param || attrs[a.name] == "":
			r.stop(Create, Needless, "the schema requires %s, and %s %s doesn't", a.name, r.def.method, r.def.createPath)
			return nil, true
		case !in.Made:
			r.stop(Create, standin.Other, "%s is required for GET %s, and %s %s doesn't make a thing there", a.name, r.def.readAt, r.def.method, r.def.createPath)
			return nil, true
		case in.Giver == standin.Unsaid:
			r.stop(Create, IDUnsaid, "%s is required for GET %s, and neither answer has a property for it", a.name, r.def.readAt)
			return nil, true
		case !r.forgiven[standin.ID]:
			r.stop(Create, standin.ID, "ubx refuses the create: the schema requires %s, and only the answer to %s %s has it", a.name, r.def.method, r.def.createPath)
			return nil, true
		}
		out[a.name] = adopted
	}
	if a := pathAttribute(types, in.Param); in.Giver == standin.ByAPI && r.forgiven[standin.ID] && a != "" {
		out[a] = adopted
	}
	for _, s := range r.def.stands {
		// The smallest input leaves it out, and the fullest has another value than
		// the setting.
		v := s.said
		if r.full {
			v = s.another
		}
		swap(in.Body, s.at, v) // to compare the answer with
		if swap(out, s.at, v); !r.full {
			out = without(out, s.at)
		} else if len(s.at) == 1 {
			out[s.at[0]] = v
		}
	}
	return out, false
}

// swap puts another value at a path that a body has one at.
func swap(body map[string]any, at []string, v string) {
	name, ok := attrFor(body, at[0])
	if !ok {
		return
	}
	if len(at) == 1 {
		body[name] = v
	} else if in, ok := body[name].(map[string]any); ok {
		swap(in, at[1:], v)
	}
}

// without is a copy that hasn't the value at a path.
func without(body map[string]any, at []string) map[string]any {
	body = maps.Clone(body)
	name, ok := attrFor(body, at[0])
	if !ok {
		return body
	}
	if len(at) == 1 {
		delete(body, name)
	} else if in, ok := body[name].(map[string]any); ok {
		body[name] = without(in, at[1:])
	}
	return body
}

// stood says whether the state has what a setting stands for, and a plan with
// another value that the thing has to be made again.
func (r *round) stood(state tftypes.Value) string {
	for _, s := range r.def.stands {
		is, other := s.said, s.another
		if r.full {
			is, other = other, is
		}
		at := strings.Join(s.at, ".")
		if v, ok := valueAt(state, s.at); !ok || plain(v) != is {
			return fmt.Sprintf("%s was to be %s, and the state has %v", at, is, plain(v))
		}
		next, err := with(state, s.at, other)
		if err != nil {
			return err.Error()
		}
		if n, err := r.p.replaces(r.ctx, r.def.name, state, next); err != nil || n != 1 {
			return fmt.Sprintf("a plan with another %s says that %d attributes are fixed: %v", at, n, err)
		}
		if next, err = with(state, s.at, nil); err != nil {
			return err.Error()
		}
		if n, err := r.p.replaces(r.ctx, r.def.name, state, next); err != nil || n != 0 {
			return fmt.Sprintf("a plan that leaves %s out says that %d attributes are fixed: %v", at, n, err)
		}
	}
	return ""
}

// standInFor is a value for an attribute that the API doesn't ask for.
func standInFor(t tftypes.Type) any {
	switch {
	case t.Is(tftypes.Number):
		return json.Number("1")
	case t.Is(tftypes.Bool):
		return true
	case t.Is(tftypes.String), t.Is(tftypes.DynamicPseudoType):
		return "example"
	case elementOf(t) != nil:
		return []any{}
	}
	return map[string]any{}
}

// drop takes a property out of the input.
func drop(v any, path []string) bool {
	switch in := v.(type) {
	case []any:
		done := false
		for _, e := range in {
			done = drop(e, path) || done
		}
		return done
	case map[string]any:
		if len(path) == 0 {
			return false
		}
		if len(path) > 1 && drop(in[path[0]], path[1:]) {
			return true
		}
		_, had := in[path[0]]
		delete(in, path[0])
		return had
	}
	return false
}

// pathAttribute is the attribute for a parameter of a path. The provider
// calls it <name>_path if the answer has something else under the name.
func pathAttribute(types map[string]tftypes.Type, param string) string {
	for _, name := range []string{param + "_path", param, param + "_path2"} {
		if t, ok := types[name]; ok && (t.Is(tftypes.String) || t.Is(tftypes.Number)) {
			return name
		}
	}
	return ""
}

// look reads the thing and stops if there is none.
func (r *round) look(step Step, state tftypes.Value) (tftypes.Value, bool) {
	got, err := r.p.read(r.ctx, r.def.name, state)
	if err != nil {
		r.failed(step, err)
		return got, true
	}
	if got.IsNull() {
		r.failed(step, errors.New("the read found nothing"))
		return got, true
	}
	for _, v := range []tftypes.Value{state, got} {
		if r.kubernetes() && strings.Contains(v.String(), standin.Told) {
			r.stop(step, Told, "the state has the annotation %s", standin.Applied)
			return got, true
		}
	}
	return got, false
}

// hides says whether the API takes a property and never shows it. The state then
// has to keep what was sent.
func (r *round) hides(path []string) bool {
	a, ok := r.api.(interface{ Hides([]string) bool })
	return ok && a.Hides(path)
}

func (r *round) has(state tftypes.Value, c standin.Change) bool {
	v, ok := valueAt(state, c.Path)
	return ok && same(plain(v), c.Value)
}

// missing says why a value that the API shows isn't in the state.
func (r *round) missing(step Step, state tftypes.Value, c standin.Change) Result {
	answer, place := r.api.Seen()
	raw, _ := json.Marshal(answer)
	what := fmt.Sprintf("%s was sent as %v and isn't in the state. GET %s answers %s", strings.Join(c.Path, "."), c.Value, r.def.readAt, raw)
	if len(place) > 0 && !r.forgiven[standin.Wrapper] {
		return r.stop(step, standin.Wrapper, "%s", what)
	}
	if a, ok := attrPath(state, c.Path); ok && a != strings.Join(c.Path, ".") {
		return r.stop(step, standin.Names, "%s", what)
	}
	return r.stop(step, Lost, "%s", what)
}

// attrPath is the path of a property as the schema writes it.
func attrPath(state tftypes.Value, path []string) (string, bool) {
	t := state.Type()
	var out []string
	for _, name := range path {
		obj, ok := t.(tftypes.Object)
		if !ok {
			return "", false
		}
		a, ok := attrFor(obj.AttributeTypes, name)
		if !ok {
			return "", false
		}
		out, t = append(out, a), obj.AttributeTypes[a]
	}
	return strings.Join(out, "."), true
}

// count compares every single value of an answer with the state.
func (r *round) count(answer any, state tftypes.Value) {
	m, _ := answer.(map[string]any)
	for _, c := range leaves(m, nil) {
		if c.Path[len(c.Path)-1] == standin.Applied {
			continue
		}
		r.out.Values++
		if v, ok := valueAt(state, c.Path); !ok || plain(v) == nil {
			r.out.Unshown++
		}
	}
}

// leaves are the values in an object. An array is one value.
func leaves(m map[string]any, path []string) []standin.Change {
	var out []standin.Change
	for _, name := range slices.Sorted(keys(m)) {
		at := append(slices.Clone(path), name)
		if in, ok := m[name].(map[string]any); ok && len(in) > 0 {
			out = append(out, leaves(in, at)...)
		} else if m[name] != nil {
			out = append(out, standin.Change{Path: at, Value: m[name]})
		}
	}
	return out
}

// same says whether a value of the state is the one of the API. Names count by
// their letters, and what one of them has as null or not at all is the same.
func same(state, sent any) bool {
	switch sent := sent.(type) {
	case map[string]any:
		have, ok := state.(map[string]any)
		if !ok {
			return false
		}
		for name, v := range sent {
			a, _ := attrFor(have, name)
			if v != nil && !same(have[a], v) {
				return false
			}
		}
		return true
	case []any:
		have, ok := state.([]any)
		if !ok || len(have) != len(sent) {
			return false
		}
		for i := range sent {
			if !same(have[i], sent[i]) {
				return false
			}
		}
		return true
	}
	x, _ := json.Marshal(state)
	y, _ := json.Marshal(sent)
	return string(x) == string(y)
}

func keys[T any](m map[string]T) func(func(string) bool) {
	return func(yield func(string) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}
