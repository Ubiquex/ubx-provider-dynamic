package standin

import "strings"

// Deny is what the API refuses with a 403, whatever the request says, as it does
// for a login that lacks a right.
type Deny struct {
	// Reads are the ones before the next write. The provider makes some before it
	// sends a change.
	Reads bool
	// Writes is every request that makes, changes or deletes something.
	Writes bool
	Text   string
}

// Denied is the reason of a request that Deny refused.
const Denied Reason = "denied"

// Deny sets what is refused from now on. Reset ends it.
func (s *Standin) Deny(d Deny) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.deny = d
}

// Writes says of a request whether it is one that makes, changes or deletes
// something. The API of AWS takes a POST for its reads too, and has the action
// behind the path, and some of Google's policies are read with a POST.
func (e Exchange) Writes() bool {
	path, _, _ := strings.Cut(e.Path, "?")
	return e.Method != "GET" && !strings.HasSuffix(path, "getIamPolicy") && !strings.HasSuffix(e.Path, " GetResource") && !strings.HasSuffix(e.Path, " GetResourceRequestStatus")
}

// denies refuses a request if it is to be refused.
func (s *Standin) denies(e *Exchange) bool {
	no := s.deny.Reads
	if e.Writes() {
		no, s.deny.Reads = s.deny.Writes, false
	}
	if no {
		e.Status, e.Reason, e.Text = 403, Denied, s.deny.Text
	}
	return no
}
