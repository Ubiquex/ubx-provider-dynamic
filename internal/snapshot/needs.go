package snapshot

import (
	"fmt"
	"maps"
	"slices"

	"github.com/ubiquex/ubx-provider-dynamic/internal/auth"
	"github.com/ubiquex/ubx-provider-dynamic/internal/settings"
)

// Needs is what a provider needs from the one who runs it, and what an approver has
// to know of it, as ADR 0025 has it.
type Needs struct {
	// Environment has the variables that it reads. ubx gives it these, and the few
	// that every program gets.
	Environment []string `json:"environment"`
	// TalksTo has the hosts that it sends to. *.example.com is every host below
	// example.com. It sends to no other, but to one that a setting names.
	TalksTo []string `json:"talks_to"`
	// Stays has the settings that can't change while a stack has a resource of it.
	Stays []string `json:"stays"`
}

// Equal is that two say the same.
func (n *Needs) Equal(other *Needs) bool {
	if n == nil || other == nil {
		return n == other
	}
	return slices.Equal(n.Environment, other.Environment) && slices.Equal(n.TalksTo, other.TalksTo) && slices.Equal(n.Stays, other.Stays)
}

// needsOf is what a group needs: the variables of its logins, and the hosts of its
// members and of those logins.
func needsOf(provider string, members map[string]*MemberSnapshot) (*Needs, error) {
	n := &Needs{Environment: []string{}, TalksTo: []string{}, Stays: settings.Stay(provider)}
	if n.Stays == nil {
		n.Stays = []string{}
	}
	add := func(to *[]string, all []string) {
		for _, one := range all {
			if !slices.Contains(*to, one) {
				*to = append(*to, one)
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(members)) {
		m := members[name]
		at, err := settings.Hosts(provider, m.BaseURL)
		if err != nil {
			return nil, fmt.Errorf("member %q: %w", name, err)
		}
		login, err := auth.NeedsOf(m.Auth.Type, m.Auth.Params)
		if err != nil {
			return nil, fmt.Errorf("member %q: %w", name, err)
		}
		add(&n.TalksTo, at)
		add(&n.TalksTo, login.Hosts)
		add(&n.Environment, login.Environment)
	}
	slices.Sort(n.TalksTo)
	return n, nil
}
