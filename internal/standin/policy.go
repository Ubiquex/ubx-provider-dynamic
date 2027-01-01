package standin

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
)

// This file is who may do what on a thing of Google. Every thing that has the methods
// getIamPolicy and setIamPolicy has a policy from the beginning, and others have rights
// in it. What the documents don't say is from https://cloud.google.com/iam/docs/policies
// and https://cloud.google.com/iam/docs/reference/rest/v1/Policy.

// guard is a pair of methods that reads and writes a policy.
type guard struct {
	get, set *operation
	// query is the parameter of the read that asks for a version, and body the two
	// properties that do. There is at most one of them.
	query string
	body  []string
	// in is the property of the write that has the policy, or "" if the body is it.
	in string
	// conditions is that the client can ask to see them.
	conditions bool
}

// policy is one of a thing.
type policy struct {
	is     map[string]any
	writes int
}

func (p *policy) etag() string { return fmt.Sprintf("BwX%08d=", p.writes) }

// guards finds the two methods of a node.
func (s *Spec) guards(ops map[string]*operation) {
	g := &guard{get: ops["getIamPolicy"], set: ops["setIamPolicy"]}
	if g.get == nil || g.set == nil {
		return
	}
	for _, p := range g.get.params {
		if strings.HasSuffix(strings.ToLower(p.name), "requestedpolicyversion") {
			g.query = p.name
		}
	}
	for _, name := range sortedKeys(s.allProps(s.wholeBody(g.get))) {
		for _, in := range sortedKeys(s.allProps(s.allProps(s.wholeBody(g.get))[name])) {
			if in == "requestedPolicyVersion" {
				g.body = []string{name, in}
			}
		}
	}
	g.conditions = g.query != "" || g.body != nil
	if s.allProps(s.wholeBody(g.set))["policy"] != nil {
		g.in = "policy"
	}
	if s.guarded == nil {
		s.guarded = map[*operation]*guard{}
	}
	s.guarded[g.get], s.guarded[g.set] = g, g
}

// guardAt finds the methods for a path, and the address of the policy.
func (s *Spec) guardAt(method, path string) (*guard, *operation) {
	verb := path[strings.LastIndexAny(path, ":/")+1:]
	for o, g := range s.guarded {
		ending := o.route.template[strings.LastIndexAny(o.route.template, ":/"):]
		// "v1/{v1Id}:getIamPolicy" is for every thing that IAP is in front of, and the
		// real path is {+resource}, with slashes.
		if before, all := strings.CutSuffix(text(o.raw["path"]), "{+resource}"+ending); all && o.method == method && ending[1:] == verb &&
			strings.HasPrefix(strings.Trim(path, "/"), before) && len(o.route.parts) == strings.Count(before, "/")+1 {
			return g, o
		}
	}
	return nil, nil
}

// Guarded says whether read is where a policy is read.
func (s *Standin) Guarded(read string) bool { return s.spec.guardOf(read) != nil }

func (s *Spec) guardOf(read string) *guard {
	for o, g := range s.guarded {
		if o == g.get && blank(o.route.template) == blank(read) {
			return g
		}
	}
	return nil
}

// Policies is what the policies are that somebody has read, by their address and
// without the etag.
func (s *Standin) Policies() map[string]map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]map[string]any{}
	for at, p := range s.policies {
		var is map[string]any
		_ = json.Unmarshal([]byte(asJSON(p.is)), &is)
		out[at] = is
	}
	return out
}

// Meddle lets somebody else give a right just before each of the next n writes. What
// they write is Meddled.
func (s *Standin) Meddle(n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.meddles = n
}

// Meddled is the binding that somebody else adds.
func Meddled() map[string]any {
	return map[string]any{"role": "roles/browser", "members": []any{"user:somebody@example.com"}}
}

// TakeAway is that somebody takes away every right that others don't have from the beginning.
func (s *Standin) TakeAway() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.policies {
		for i := range p.is["bindings"].([]any) {
			b := asMap(p.is["bindings"].([]any)[i])
			b["members"] = slices.DeleteFunc(b["members"].([]any), func(who any) bool { return !strings.Contains(text(who), "example.com") })
		}
		p.writes++
	}
}

// theirs is what others have in every policy: a right, one of an account that is gone,
// one with a condition, and who is written down when they read.
func theirs(conditions bool) map[string]any {
	p := map[string]any{"version": json.Number("1"), "somethingNew": map[string]any{"since": json.Number("2027")},
		"auditConfigs": []any{map[string]any{"service": "allServices", "auditLogConfigs": []any{map[string]any{"logType": "DATA_READ", "exemptedMembers": []any{"user:eve@example.com"}}}}},
		"bindings": []any{
			map[string]any{"role": "roles/viewer", "members": []any{"user:eve@example.com", "deleted:user:old@example.com?uid=123"}},
			map[string]any{"role": "projects/made-up/roles/mine", "members": []any{"group:all@example.com"}}}}
	if conditions {
		p["version"] = json.Number("3")
		p["bindings"] = append(p["bindings"].([]any), map[string]any{"role": "roles/viewer", "members": []any{"domain:example.com"},
			"condition": map[string]any{"title": "until spring", "expression": "request.time < timestamp('2030-03-20T00:00:00Z')"}})
	}
	return p
}

var (
	aRole   = regexp.MustCompile(`^((projects|organizations)/[^/]+/)?roles/[A-Za-z0-9_.]+$`)
	aMember = regexp.MustCompile(`^(allUsers|allAuthenticatedUsers|(deleted:)?(user|serviceAccount|group|domain|principal|principalSet|projectOwner|projectEditor|projectViewer):.+)$`)
	byEmail = regexp.MustCompile(`^(deleted:)?(user|serviceAccount|group|domain):`)
)

// servePolicy reads or writes a policy.
func (s *Standin) servePolicy(req *http.Request, raw []byte, e *Exchange, g *guard, o *operation) any {
	refuse := func(status int, reason Reason, format string, args ...any) any {
		e.Status, e.Reason, e.Text = status, reason, fmt.Sprintf(format, args...)
		return map[string]any{"error": map[string]any{"code": status, "message": e.Text}}
	}
	query := req.URL.Query()
	for _, name := range sortedKeys(query) {
		if !o.has(name) {
			return refuse(400, Query, "Unknown name %q: Cannot bind query parameter", name)
		}
	}
	var body map[string]any
	if len(raw) > 0 {
		if o.bodies["application/json"] == nil {
			return refuse(400, Unknown, "there is a body, and %s %s takes none", o.method, o.route.template)
		}
		if !strings.HasPrefix(e.Type, "application/json") {
			return refuse(400, Media, "a body of type %s isn't taken", e.Type)
		}
		dec := json.NewDecoder(strings.NewReader(string(raw)))
		dec.UseNumber()
		if err := dec.Decode(&body); err != nil {
			return refuse(400, Value, "Invalid JSON payload received: %v", err)
		}
	}
	at := strings.TrimRight(req.URL.Path[:strings.LastIndexAny(req.URL.Path, ":/")], "/")
	if key := s.keyAt(at); s.Made && key != "" && s.google[key] == nil {
		return refuse(404, Gone, "Resource '%s' was not found", at)
	}
	p := s.policies[at]
	if p == nil {
		p = &policy{is: theirs(g.conditions)}
		s.policies[at] = p
	}
	if o == g.get {
		asked := query.Get(g.query)
		if g.body != nil {
			for name := range body {
				if name != g.body[0] {
					return refuse(400, Unknown, "Unknown name %q: Cannot find field", name)
				}
			}
			asked = fmt.Sprint(asMap(body[g.body[0]])[g.body[1]])
		}
		e.Status = 200
		return p.shown(asked == "3")
	}

	sent := body
	if g.in != "" {
		for name := range body {
			if name != g.in && name != "updateMask" {
				return refuse(400, Unknown, "Unknown name %q: Cannot find field", name)
			}
		}
		sent = asMap(body[g.in])
	}
	if sent == nil {
		return refuse(400, NoBody, "a policy is required")
	}
	if s.meddles > 0 {
		s.meddles--
		p.is["bindings"] = append(p.is["bindings"].([]any), Meddled())
		p.writes++
	}
	status := 409 // ABORTED
	if g.set.method == "PUT" || g.query != "" && !strings.Contains(g.query, ".") {
		status = 412 // conditionNotMet, at storage and at compute
	}
	switch tag := text(sent["etag"]); {
	case tag == "":
		return refuse(400, Header, "the write has no etag, and would undo what somebody else does")
	case tag != p.etag():
		return refuse(status, Header, "There were concurrent policy changes. Please retry the whole read-modify-write with exponential backoff. The request's ETag '%s' did not match the current policy's ETag '%s'.", tag, p.etag())
	}
	known := s.spec.allProps(s.spec.wholeBody(g.set))
	if g.in != "" {
		known = s.spec.allProps(known[g.in])
	}
	for name, v := range sent {
		if known[name] == nil && p.is[name] == nil {
			return refuse(400, Unknown, "Unknown name %q at 'policy': Cannot find field", name)
		}
		if v == nil {
			return refuse(400, Null, "%s is null", name)
		}
	}
	version := fmt.Sprint(sent["version"])
	all, _ := sent["bindings"].([]any)
	for _, one := range all {
		b := asMap(one)
		if !aRole.MatchString(text(b["role"])) || strings.Contains(text(b["role"]), "_withcond_") {
			return refuse(400, Value, "Role %s is not supported for this resource.", text(b["role"]))
		}
		members, _ := b["members"].([]any)
		if len(members) == 0 {
			return refuse(400, Value, "the binding for %s has no members", text(b["role"]))
		}
		for i, who := range members {
			if !aMember.MatchString(text(who)) {
				return refuse(400, Value, "Invalid value for member: %s", text(who))
			}
			if byEmail.MatchString(text(who)) {
				kind := byEmail.FindString(text(who))
				members[i] = kind + strings.ToLower(text(who)[len(kind):])
			}
		}
		if version != "3" { // "any conditions in the policy are lost"
			delete(b, "condition")
		} else if c, ok := b["condition"]; ok && (text(asMap(c)["title"]) == "" || text(asMap(c)["expression"]) == "") {
			return refuse(400, Missing, "a condition needs a title and an expression")
		}
	}
	delete(sent, "etag")
	p.is = sent
	p.writes++
	s.makes++
	e.Status = 200
	return p.shown(true)
}

// shown is a policy as the API shows it. Who doesn't ask for version 3 sees another
// role in the place of one with a condition.
func (p *policy) shown(all bool) map[string]any {
	var out map[string]any
	dec := json.NewDecoder(strings.NewReader(asJSON(p.is)))
	dec.UseNumber()
	_ = dec.Decode(&out)
	out["etag"] = p.etag()
	if list, _ := out["bindings"].([]any); !all {
		for _, one := range list {
			if b := asMap(one); b["condition"] != nil {
				delete(b, "condition")
				b["role"] = text(b["role"]) + "_withcond_5b8c1a2f3d4e"
			}
		}
		out["version"] = 1
	}
	return out
}

// keyAt is the address of the thing at a path, as it is known here. A project isn't
// made here, and neither is what this API has no create for.
func (s *Standin) keyAt(path string) string {
	r, values := s.spec.find(path)
	if r == nil || s.spec.resources[r] == nil {
		return ""
	}
	return s.googleKey(s.spec.resources[r], values)
}

func asJSON(v any) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}
