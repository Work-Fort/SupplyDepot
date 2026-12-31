// SPDX-License-Identifier: Apache-2.0

package domain

import (
	"fmt"
	"slices"
	"sort"
)

const (
	maxPolicyBytes   = 1 << 20
	maxPolicyEntries = 1000
)

// Policy is what a policy document says. Whoever no rule names may do nothing;
// rules only add.
type Policy struct {
	Groups []PolicyGroup
	Rules  []PolicyRule
	Tests  []PolicyTest
}

// PolicyGroup is a named list of principals.
type PolicyGroup struct {
	Name    string
	Members []string
}

// groupMembers are the entries of a group, or nil when there is none.
func (p Policy) groupMembers(name string) []string {
	i := slices.IndexFunc(p.Groups, func(g PolicyGroup) bool { return g.Name == name })
	if i < 0 {
		return nil
	}
	return p.Groups[i].Members
}

// PolicyRule gives capabilities, as written, to principals.
type PolicyRule struct {
	ID           string   `json:"id,omitempty"`
	Description  string   `json:"description,omitempty"`
	Principals   []string `json:"principals"`
	Capabilities []string `json:"capabilities"`
}

// Equal reports whether two rules say the same, in the same order.
func (r PolicyRule) Equal(other PolicyRule) bool {
	return r.ID == other.ID && r.Description == other.Description &&
		slices.Equal(r.Principals, other.Principals) && slices.Equal(r.Capabilities, other.Capabilities)
}

// PolicyTest is an assertion that must hold for a policy to be saved.
type PolicyTest struct {
	Name      string   `json:"name,omitempty"`
	Principal string   `json:"principal"`
	Allow     []string `json:"allow,omitempty"`
	Deny      []string `json:"deny,omitempty"`
}

// Equal reports whether two assertions say the same, in the same order.
func (t PolicyTest) Equal(other PolicyTest) bool {
	return t.Name == other.Name && t.Principal == other.Principal &&
		slices.Equal(t.Allow, other.Allow) && slices.Equal(t.Deny, other.Deny)
}

// GrantSource is why somebody may do something.
type GrantSource struct {
	SuperAdmin bool
	Rule       string // its ID, or "rules[<index>]"
	Matched    string // the principal, group or team that the rule names
	Grant      string // as written
}

// Why a decision is a no.
const (
	DeniedNoGrant     = "no_grant"
	DeniedTeamUnknown = "team_membership_unknown"
)

// PolicyDecision is whether a principal may use a capability, and why.
type PolicyDecision struct {
	Principal  string // as the policy names it
	Capability Capability
	Allowed    bool
	Sources    []GrantSource
	Reason     string // when not allowed
}

// Rulebook answers who may do what by one policy, the super admins and what is
// known of the teams.
type Rulebook struct {
	groups map[string][]subject
	rules  []rulebookRule
	supers []Principal
	teams  Teams
}

type rulebookRule struct {
	name         string
	principals   []subject
	capabilities []string
}

// NewRulebook compiles a policy that has no errors; an entry that can't be
// read stands for nobody. teams may be nil when none is known.
func NewRulebook(p Policy, supers []Principal, teams Teams) *Rulebook {
	if teams == nil {
		teams = noTeams{}
	}
	b := &Rulebook{groups: map[string][]subject{}, supers: supers, teams: teams}
	subjects := func(entries []string) []subject {
		var out []subject
		for _, entry := range entries {
			if s, err := parseSubject(entry); err == nil {
				out = append(out, s)
			}
		}
		return out
	}
	for _, g := range p.Groups {
		b.groups[g.Name] = subjects(g.Members)
	}
	for i, r := range p.Rules {
		b.rules = append(b.rules, rulebookRule{ruleName(i, r), subjects(r.Principals), r.Capabilities})
	}
	return b
}

func ruleName(i int, r PolicyRule) string {
	if r.ID != "" {
		return r.ID
	}
	return fmt.Sprintf("rules[%d]", i)
}

// members are the subjects that s stands for, once its group is opened. A
// group in a group stands for nobody.
func (b *Rulebook) members(s subject) []subject {
	if s.group == "" {
		return []subject{s}
	}
	return slices.DeleteFunc(slices.Clone(b.groups[s.group]), func(m subject) bool { return m.group != "" })
}

// Decide answers whether p may use c.
func (b *Rulebook) Decide(p Principal, c Capability) PolicyDecision {
	return b.decide(subject{Principal: p}, c)
}

func (b *Rulebook) decide(who subject, c Capability) PolicyDecision {
	d := PolicyDecision{Principal: who.String(), Capability: c, Reason: DeniedNoGrant}
	if who.team == "" && !who.prefix && slices.Contains(b.supers, who.Principal) {
		d.Sources = append(d.Sources, GrantSource{SuperAdmin: true, Matched: d.Principal, Grant: "*"})
	}
	for _, r := range b.rules {
		grants := slices.DeleteFunc(slices.Clone(r.capabilities), func(grant string) bool { return !gives(grant, c) })
		if len(grants) == 0 {
			continue
		}
		for _, entry := range r.principals {
			if !slices.ContainsFunc(b.members(entry), func(m subject) bool {
				yes, known := m.covers(who, b.teams)
				if !known {
					d.Reason = DeniedTeamUnknown
				}
				return yes
			}) {
				continue
			}
			for _, grant := range grants {
				d.Sources = append(d.Sources, GrantSource{Rule: r.name, Matched: entry.String(), Grant: grant})
			}
		}
	}
	if d.Allowed = len(d.Sources) > 0; d.Allowed {
		d.Reason = ""
	}
	return d
}

// WhoMay lists everyone who may use c, by name: principals, names ending in
// "*", and teams whose members aren't known.
func (b *Rulebook) WhoMay(c Capability) []PolicyDecision {
	found := map[string]subject{}
	add := func(s subject) { found[s.String()] = s }
	for _, p := range b.supers {
		add(subject{Principal: p})
	}
	for _, r := range b.rules {
		if !slices.ContainsFunc(r.capabilities, func(grant string) bool { return gives(grant, c) }) {
			continue
		}
		for _, entry := range r.principals {
			for _, s := range b.members(entry) {
				people, known := b.expand(s)
				if !known {
					add(s)
				}
				for _, one := range people {
					add(one)
				}
			}
		}
	}
	out := make([]PolicyDecision, 0, len(found))
	for _, s := range found {
		out = append(out, b.decide(s, c))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Principal < out[j].Principal })
	return out
}

// expand replaces a team by its members, if they are known.
func (b *Rulebook) expand(s subject) (people []subject, known bool) {
	if s.team == "" {
		return []subject{s}, true
	}
	members, known := b.teams.Members(s.team)
	for _, m := range members {
		people = append(people, subject{Principal: m})
	}
	return people, known
}

// TestResult is the outcome of one permission of an assertion.
type TestResult struct {
	Index    int
	Test     PolicyTest
	Want     bool
	Decision PolicyDecision
}

// Passed reports whether the assertion held.
func (r TestResult) Passed() bool { return r.Decision.Allowed == r.Want }

// Run checks assertions, which have no errors, against the policy.
func (b *Rulebook) Run(tests []PolicyTest) []TestResult {
	var out []TestResult
	for i, t := range tests {
		p, err := ParsePolicyPrincipal(t.Principal)
		if err != nil {
			continue
		}
		for _, list := range []struct {
			names []string
			want  bool
		}{{t.Allow, true}, {t.Deny, false}} {
			for _, name := range list.names {
				if c, ok := FindCapability(name); ok {
					out = append(out, TestResult{i, t, list.want, b.Decide(p, c.Name)})
				}
			}
		}
	}
	return out
}
