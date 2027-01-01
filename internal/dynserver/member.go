package dynserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/ubiquex/ubx-provider-dynamic/internal/about"
	"github.com/ubiquex/ubx-provider-dynamic/internal/discoverydoc"
	"github.com/ubiquex/ubx-provider-dynamic/internal/names"
	"github.com/ubiquex/ubx-provider-dynamic/internal/resourcemap"
	"github.com/ubiquex/ubx-provider-dynamic/internal/restexec"
	"github.com/ubiquex/ubx-provider-dynamic/internal/unsent"
)

// One member with one role on one thing of Google is a resource. The API has no such
// thing: it has the policy of the thing, read whole and written whole, with everybody
// else's rights in it. So a create reads the policy, puts the member in and writes it,
// and a delete takes that member out. What else is in the policy goes back as it came,
// also what nobody here knows.
//
// The etag of the read is in the write. If somebody else was faster the API refuses,
// and all of it begins again with a new read.

const (
	aRole, aMember, aCondition = "role", "member", "condition"

	// withConditions is the version of a policy that can have conditions. The read has
	// to ask for it, or the conditions of others are missing in the answer. A
	// write with less takes them away. https://cloud.google.com/iam/docs/policies#versions
	withConditions = 3

	// hiddenCondition is in the role that an API shows in the place of one with a condition, if
	// the read didn't ask for that.
	hiddenCondition = "_withcond_"
)

var inCondition = []string{"title", "description", "expression"}

// policy is how the policy is read and written, or nil if the type is another one.
func (rt *ResourceType) policy() *discoverydoc.Policy {
	return discoverydoc.OwnOf(rt.ReadOperation).Policy
}

// memberType is the type for one member of a policy.
func memberType(res resourcemap.Resource) (*ResourceType, error) {
	p := discoverydoc.OwnOf(res.ReadOperation).Policy
	rt := &ResourceType{Resource: res, Names: names.Tree{}, Needs: map[*openapi3.Operation]needs{}}
	fixed := func(name string) { rt.Names[name] = &names.Name{Real: name, CreateOnly: true} }
	text := func(name, says string, required bool) *tfprotov6.SchemaAttribute {
		return &tfprotov6.SchemaAttribute{Name: name, Type: tftypes.String, Required: required, Optional: !required, Description: says}
	}
	said := map[string]string{}
	for _, one := range res.ReadOperation.Parameters {
		said[one.Value.Name] = one.Value.Description
	}
	var attrs []*tfprotov6.SchemaAttribute
	for _, name := range res.PathParams {
		if slices.Contains([]string{aRole, aMember, aCondition}, name) {
			return nil, fmt.Errorf("%s: the address has a %s, and so has a policy", res.TypeName, name)
		}
		says := strings.TrimSpace(said[name])
		if says == "" {
			says = "path parameter of the thing that the right is for"
		}
		if p.Whole {
			says = "the whole path of the thing that the right is for"
			rt.Needs[res.ReadOperation], rt.Needs[res.CreateOperation] = needs{whole: res.PathParams}, needs{whole: res.PathParams}
		}
		attrs = append(attrs, text(name, says, true))
		fixed(name)
	}
	attrs = append(attrs,
		text(aRole, "what the member may do: roles/run.invoker, or a role of a project or an organization, projects/{project}/roles/{role} or organizations/{organization}/roles/{role}. Fixed at creation", true),
		text(aMember, "who: user:{email}, serviceAccount:{email}, group:{email}, domain:{domain}, principal://..., principalSet://..., allUsers or allAuthenticatedUsers. Fixed at creation", true))
	fixed(aRole)
	fixed(aMember)
	if p.Conditions {
		attrs = append(attrs, &tfprotov6.SchemaAttribute{Name: aCondition, Optional: true,
			Description: "when the right counts. The same role without the condition is another right. Fixed at creation",
			NestedType: &tfprotov6.SchemaObject{Nesting: tfprotov6.SchemaObjectNestingModeSingle, Attributes: []*tfprotov6.SchemaAttribute{
				text("title", "a short name for the condition", true),
				text("description", "what the condition is for", false),
				text("expression", "the condition in CEL, such as resource.name.startsWith(\"projects/_/buckets/b/objects/a\")", true),
			}}})
		fixed(aCondition)
		rt.Names[aCondition].Children = names.Tree{}
		for _, name := range inCondition {
			rt.Names[aCondition].Children[name] = &names.Name{Real: name, CreateOnly: true}
		}
	}
	rt.findStands(attrs)
	block := &tfprotov6.SchemaBlock{Version: 1, Attributes: attrs, Description: about.Member(res.TypeName)}
	rt.SaidBy = about.FromMember
	rt.Schema, rt.ObjectType = &tfprotov6.Schema{Version: 1, Block: block}, block.ValueType().(tftypes.Object)
	return rt, nil
}

// memberIdentity are the attributes that find one: the address of the thing, and what the policy
// has about it. One without a condition is found without one.
func (rt *ResourceType) memberIdentity() []string {
	out := append(rt.Address(), aRole, aMember)
	if rt.policy().Conditions {
		for _, name := range inCondition {
			out = append(out, aCondition+"."+name)
		}
	}
	return out
}

// member is one member with one role. when is the condition, or nil.
type member struct {
	role, who string
	when      map[string]string
}

// memberIn reads it from a state. What isn't known yet is "" there.
func memberIn(state tftypes.Value) (m member, known bool, err error) {
	var all map[string]tftypes.Value
	if err := state.As(&all); err != nil {
		return m, false, err
	}
	known = true
	text := func(in map[string]tftypes.Value, name string) string {
		v, ok := in[name]
		if !ok || v.IsNull() {
			return ""
		}
		if known = known && v.IsKnown(); !v.IsKnown() {
			return ""
		}
		var s string
		if e := v.As(&s); e != nil {
			err = e
		}
		return s
	}
	m.role, m.who = text(all, aRole), text(all, aMember)
	if c, ok := all[aCondition]; ok && !c.IsNull() {
		if !c.IsKnown() {
			return m, false, nil
		}
		var in map[string]tftypes.Value
		if err := c.As(&in); err != nil {
			return m, false, err
		}
		m.when = map[string]string{}
		for _, name := range inCondition {
			m.when[name] = text(in, name)
		}
	}
	return m, known, err
}

var aWholeRole = regexp.MustCompile(`^((projects|organizations)/[^/]+/)?roles/[^/]+$`)

// wrong says what is wrong with a member before anything is sent.
func (m member) wrong() error {
	switch {
	case m.role != "" && !aWholeRole.MatchString(m.role):
		short := m.role[strings.LastIndex(m.role, "/")+1:]
		if short == "" {
			short = "{role}"
		}
		return fmt.Errorf("the role %q isn't the whole name of one. Write roles/%s, or projects/{project}/roles/%s or organizations/{organization}/roles/%s for a role that somebody made there", m.role, short, short, short)
	case m.who != "" && m.who != "allUsers" && m.who != "allAuthenticatedUsers" && !strings.Contains(m.who, ":"):
		return fmt.Errorf("the member %q doesn't say what it is. Write serviceAccount:%s, user:%s, group:%s or domain:%s, or allUsers or allAuthenticatedUsers", m.who, m.who, m.who, m.who, m.who)
	}
	return nil
}

// whole says what is missing in a member that is to be looked for, or wrong.
func (m member) whole() error {
	if m.role == "" || m.who == "" {
		return fmt.Errorf("a right has a role and a member, beside the thing that it is for")
	}
	return m.wrong()
}

func (m member) String() string {
	s := fmt.Sprintf("%s with %s", m.who, m.role)
	if m.when != nil {
		s += fmt.Sprintf(" under the condition %q", m.when["title"])
	}
	return s
}

// notAMember is that a state has something in it that no policy can have.
func (rt *ResourceType) notAMember(v *tfprotov6.DynamicValue) error {
	if v == nil || rt.policy() == nil {
		return nil
	}
	is, err := v.Unmarshal(rt.ObjectType)
	if err != nil || is.IsNull() {
		return err
	}
	m, _, err := memberIn(is)
	if err != nil {
		return err
	}
	return m.wrong()
}

// asGoogle is a member as Google writes it. It makes the letters of an email and a
// domain small, whatever somebody has written. Everything else counts as it is: a
// principal has names in it, and deleted:serviceAccount:{email}?uid={number} isn't the
// account that has this email now.
func asGoogle(who string) string {
	before, after := "", who
	if rest, ok := strings.CutPrefix(who, "deleted:"); ok {
		before, after = "deleted:", rest
	}
	kind, name, ok := strings.Cut(after, ":")
	if ok && slices.Contains([]string{"user", "serviceAccount", "group", "domain"}, kind) {
		return before + kind + ":" + strings.ToLower(name)
	}
	return who
}

// bindings are the ones of a policy.
func bindings(policy map[string]any) []any {
	all, _ := policy["bindings"].([]any)
	return all
}

// binds is that a binding is for the role and the condition of m.
func (m member) binds(binding any) bool {
	b, _ := binding.(map[string]any)
	if role, _ := b["role"].(string); role != m.role {
		return false
	}
	when, _ := b["condition"].(map[string]any)
	if len(when) == 0 || m.when == nil {
		return len(when) == 0 && m.when == nil
	}
	return !slices.ContainsFunc(inCondition, func(name string) bool {
		is, _ := when[name].(string)
		return is != m.when[name]
	})
}

func (m member) is(who any) bool {
	s, _ := who.(string)
	return s != "" && asGoogle(s) == asGoogle(m.who)
}

// in is that a policy has m.
func (m member) in(policy map[string]any) bool {
	return slices.ContainsFunc(bindings(policy), func(b any) bool {
		if !m.binds(b) {
			return false
		}
		members, _ := b.(map[string]any)["members"].([]any)
		return slices.ContainsFunc(members, m.is)
	})
}

// put is a policy with m in it, and everything else as it was.
func (m member) put(policy map[string]any) map[string]any {
	all := slices.Clone(bindings(policy))
	if i := slices.IndexFunc(all, m.binds); i >= 0 {
		b := maps.Clone(all[i].(map[string]any))
		members, _ := b["members"].([]any)
		b["members"] = append(slices.Clone(members), m.who)
		all[i] = b
		return rebound(policy, all)
	}
	b := map[string]any{"role": m.role, "members": []any{m.who}}
	if m.when != nil {
		when := map[string]any{}
		for name, v := range m.when {
			if v != "" {
				when[name] = v
			}
		}
		b["condition"] = when
	}
	return rebound(policy, append(all, b))
}

// take is a policy without m. A binding that has nobody left goes too.
func (m member) take(policy map[string]any) map[string]any {
	var all []any
	for _, one := range bindings(policy) {
		if m.binds(one) {
			b := maps.Clone(one.(map[string]any))
			members, _ := b["members"].([]any)
			left := slices.DeleteFunc(slices.Clone(members), m.is)
			if len(left) == 0 && len(members) > 0 {
				continue
			}
			b["members"], one = left, b
		}
		all = append(all, one)
	}
	return rebound(policy, all)
}

// rebound is a policy with other bindings. Its version is the one that can have
// conditions if there were any before or are any now: without that, the API takes those
// of others away, or refuses.
func rebound(policy map[string]any, all []any) map[string]any {
	conditions := slices.ContainsFunc(slices.Concat(bindings(policy), all), func(b any) bool {
		m, _ := b.(map[string]any)
		return m["condition"] != nil
	})
	out := maps.Clone(policy)
	if out == nil {
		out = map[string]any{}
	}
	if out["bindings"] = all; len(all) == 0 {
		delete(out, "bindings")
	}
	if conditions {
		out["version"] = withConditions
	}
	return out
}

// readPolicy reads the whole policy.
func (rt *ResourceType) readPolicy(ctx context.Context, client *restexec.Client, params map[string]string) (map[string]any, error) {
	ctx, cancel := withOperationTimeout(ctx, rt.Timeouts.Read)
	defer cancel()
	p := rt.policy()
	path, err := rt.address(rt.ReadPath, rt.ReadOperation, params)
	if err != nil {
		return nil, err
	}
	if p.Query != "" {
		mark := "?"
		if strings.Contains(path, "?") {
			mark = "&"
		}
		path += fmt.Sprintf("%s%s=%d", mark, p.Query, withConditions)
	}
	call := restexec.Call{Method: http.MethodGet, Path: path}
	if p.Body != nil { // one that has the version in its query takes no body, also as a POST
		call.Body = map[string]any{p.Body[0]: map[string]any{p.Body[1]: withConditions}}
	}
	_, answer, _, err := client.Send(ctx, rt.call(rt.ReadOperation, call))
	if err != nil {
		return nil, err
	}
	policy, ok := answer.(map[string]any)
	if !ok && answer != nil {
		return nil, fmt.Errorf("the API answered with something else than a policy")
	}
	return policy, nil
}

// writePolicy writes the whole policy, and has the one of the answer.
func (rt *ResourceType) writePolicy(ctx context.Context, client *restexec.Client, params map[string]string, policy map[string]any) (map[string]any, error) {
	ctx, cancel := withOperationTimeout(ctx, rt.Timeouts.Update)
	defer cancel()
	path, err := rt.address(rt.ReadPath, rt.CreateOperation, params)
	if err != nil {
		return nil, err
	}
	body := policy
	if in := rt.policy().In; in != "" {
		body = map[string]any{in: policy}
	}
	_, answer, _, err := client.Making().Send(ctx, rt.call(rt.CreateOperation, restexec.Call{Method: http.MethodPut, Path: path, Body: body}))
	now, _ := answer.(map[string]any)
	return now, err
}

// readMember is the read of one member. nil is that it isn't there, or that the thing
// isn't.
func (s *Server) readMember(ctx context.Context, rt *ResourceType, state tftypes.Value) (*tftypes.Value, []*tfprotov6.Diagnostic, error) {
	m, _, err := memberIn(state)
	if err == nil {
		err = m.whole()
	}
	params, where := rt.whereIs(state)
	if err = errors.Join(err, where); err != nil {
		return nil, diagError("read resource", err.Error()), nil
	}
	client, err := rt.requireClient()
	if err != nil {
		return nil, nil, err
	}
	policy, err := rt.readPolicy(ctx, client, params)
	if restexec.IsNotFound(err) {
		return nil, nil, nil
	}
	if err != nil {
		diags, ambiguous := classifyRESTError("read resource", err)
		return nil, diags, ambiguous
	}
	if !m.in(policy) {
		return nil, nil, nil
	}
	// What the policy has is what the state has, but for how the member is written. So
	// the state stays, and a scan has nothing to say about small letters.
	return &state, nil, nil
}

// attempts is how often a change is tried while others change the same policy, and
// pause how long it waits before the next time. It isn't the same for two that are
// trying at once.
const attempts = 12

var pause = func(attempt int) time.Duration {
	most := min(100*time.Millisecond<<attempt, 8*time.Second)
	return most/2 + rand.N(most/2)
}

// errHeld is that a member has the role already.
var errHeld = errors.New("it is there already")

// turns has one lock for each policy. Changes of the same one in this process go one
// after the other: each of them would only make the others begin again.
type turns struct{ of sync.Map }

func (t *turns) take(policy string) (leave func()) {
	m, _ := t.of.LoadOrStore(policy, new(sync.Mutex))
	m.(*sync.Mutex).Lock()
	return m.(*sync.Mutex).Unlock
}

// setMember puts m into the policy, or takes it out. wrote is that a write has left,
// whatever came of it. lost is that one had no answer: then an error doesn't say that
// nothing was done.
func (s *Server) setMember(ctx context.Context, rt *ResourceType, client *restexec.Client, params map[string]string, m member, there bool) (wrote, lost bool, err error) {
	at, err := rt.address(rt.ReadPath, rt.ReadOperation, params)
	if err != nil {
		return false, false, err
	}
	defer s.policies.take(client.BaseURL + at)()

	for attempt := 0; ; attempt++ {
		policy, err := rt.readPolicy(ctx, client, params)
		if err != nil {
			if !there && restexec.IsNotFound(err) {
				return wrote, false, nil // the thing is gone, with everybody's rights
			}
			return wrote, lost, err
		}
		if m.in(policy) == there {
			if there && !lost {
				return wrote, false, errHeld
			}
			// It was gone already, or an attempt without an answer has done it.
			return wrote, false, nil
		}
		if b := slices.IndexFunc(bindings(policy), func(b any) bool {
			is, _ := b.(map[string]any)
			role, _ := is["role"].(string)
			return strings.Contains(role, hiddenCondition)
		}); b >= 0 {
			return wrote, lost, fmt.Errorf("the policy has a right with a condition, and this API doesn't show conditions. A write would take it away from whoever has it")
		}
		next := m.take(policy)
		if there {
			next = m.put(policy)
		}
		wrote = true
		now, err := rt.writePolicy(ctx, client, params, next)
		switch {
		case err == nil:
			if m.in(now) == there {
				return true, false, nil
			}
			// The answer is the whole policy. One that says something else is from an API
			// that leaves it out, or that didn't do it.
			if policy, err = rt.readPolicy(ctx, client, params); err != nil {
				return true, true, err
			}
			if m.in(policy) == there {
				return true, false, nil
			}
			return true, false, fmt.Errorf("the API took the change, and the policy doesn't show it")
		case somebodyElse(err):
		case restexec.IsTerminal(err):
			return true, lost, err
		default:
			lost = true // it can have done its work. The next read says it
		}
		if attempt == attempts-1 {
			return true, lost, fmt.Errorf("tried %d times. %w", attempts, err)
		}
		select {
		case <-time.After(pause(attempt)):
		case <-ctx.Done():
			return true, lost, fmt.Errorf("%w, after: %w", ctx.Err(), err)
		}
	}
}

// somebodyElse is that the policy was changed after the read. Nothing else is a 409 here:
// "Aborted: There were concurrent policy changes. Please retry the whole
// read-modify-write with exponential backoff".
func somebodyElse(err error) bool {
	var refused *restexec.APIError
	return changedSince(err) || errors.As(err, &refused) && refused.StatusCode == http.StatusConflict
}

// changeMember is the create and the delete of a member.
func (s *Server) changeMember(ctx context.Context, rt *ResourceType, state tftypes.Value, there bool) (*tfprotov6.ApplyResourceChangeResponse, error) {
	what := "destroy resource"
	if there {
		what = "create resource"
	}
	m, _, err := memberIn(state)
	if err == nil {
		err = m.whole()
	}
	params, where := rt.whereIs(state)
	if err = errors.Join(err, where); err != nil {
		return unsent.Refuse(what, err.Error())
	}
	client, err := rt.change(ctx)
	if err != nil {
		return unsent.Refuse(what, err.Error())
	}
	wrote, lost, err := s.setMember(ctx, rt, client, params, m, there)
	switch {
	case errors.Is(err, errHeld):
		text := fmt.Sprintf("%s is in the policy already. Nothing was changed: a destroy later would take away a right that somebody else has given. If it is to belong to this stack, adopt it, with the lookup %s", m, rt.lookup(state))
		if wrote {
			return unmarked(what, text), nil
		}
		return unsent.Refuse(what, text)
	case err != nil && lost:
		return nil, fmt.Errorf("%s: nobody knows whether the policy was written: %w", what, err)
	case restexec.IsNotFound(err):
		// ubx tries again with these words, if the thing was made a moment ago.
		return unmarked(what, "the thing that the right is for was not found. "+err.Error()), nil
	case err != nil && !wrote && !notThereYet(err):
		return unsent.Refuse(what, err.Error())
	case err != nil:
		return unmarked(what, err.Error()), nil
	case !there:
		return &tfprotov6.ApplyResourceChangeResponse{}, nil
	}
	dv, err := tfprotov6.NewDynamicValue(rt.ObjectType, state)
	if err != nil {
		return unmarked("encode new state", err.Error()), nil
	}
	return &tfprotov6.ApplyResourceChangeResponse{NewState: &dv}, nil
}

// lookup is what ubx takes to find the resource with a state.
func (rt *ResourceType) lookup(state tftypes.Value) string {
	all, err := names.Object(state)
	if err != nil {
		return "of its attributes"
	}
	maps.DeleteFunc(all, func(_ string, v any) bool { return v == nil })
	if when, ok := all[aCondition].(map[string]any); ok {
		maps.DeleteFunc(when, func(_ string, v any) bool { return v == nil })
	}
	var out strings.Builder
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	if enc.Encode(all) != nil {
		return "of its attributes"
	}
	return strings.TrimSpace(out.String())
}
