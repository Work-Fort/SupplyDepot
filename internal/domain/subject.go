// SPDX-License-Identifier: Apache-2.0

package domain

import (
	"errors"
	"strings"
)

// Teams knows who is in a Hive team.
type Teams interface {
	// Members are the team's; ok is false when they aren't known, in which
	// case the team's grants apply to nobody.
	Members(slug string) (members []Principal, ok bool)
}

// subject is who an entry of the policy stands for: a principal, every one
// whose name starts with something, a team or a group.
//
// A bare name is a certificate's, as in allot-hub's policies, and so is "*":
// a signed-in user is never matched by an entry that doesn't say "user:".
type subject struct {
	Principal
	prefix bool
	group  string
	team   string
}

var errEntry = errors.New(`want a certificate's name, "user:<sub>", "team:<slug>" or "group:<name>"; names may end in "*"`)

func parseSubject(entry string) (subject, error) {
	if entry == "" || strings.TrimSpace(entry) != entry {
		return subject{}, errEntry
	}
	kind, name, typed := strings.Cut(entry, ":")
	if !typed {
		kind, name = string(PrincipalMTLS), entry
	}
	s := subject{Principal: Principal{Type: PrincipalType(kind), Name: name}}
	switch {
	case name == "":
		return subject{}, errEntry
	case kind == "group":
		return subject{group: name}, nil
	case kind == "team":
		if strings.Contains(name, "*") {
			return subject{}, errEntry
		}
		return subject{team: name}, nil
	case s.Type != PrincipalMTLS && s.Type != PrincipalUser:
		return subject{}, errEntry
	}
	s.Name, s.prefix = strings.CutSuffix(name, "*")
	if strings.Contains(s.Name, "*") {
		return subject{}, errEntry
	}
	if s.Type == PrincipalMTLS {
		s.Name = strings.ToLower(s.Name) // DNS names ignore case
	}
	return s, nil
}

// ParsePolicyPrincipal reads one principal as the policy names it.
func ParsePolicyPrincipal(entry string) (Principal, error) {
	s, err := parseSubject(entry)
	if err != nil || s.prefix || s.group != "" || s.team != "" {
		return Principal{}, errors.New(`want one principal: a certificate's name or "user:<sub>"`)
	}
	return s.Principal, nil
}

// PolicyName is how the policy names p.
func (p Principal) PolicyName() string {
	if p.Type == PrincipalMTLS {
		return p.Name
	}
	return p.String()
}

func (s subject) String() string {
	switch {
	case s.group != "":
		return "group:" + s.group
	case s.team != "":
		return "team:" + s.team
	case s.prefix:
		return s.PolicyName() + "*"
	}
	return s.PolicyName()
}

// covers reports whether s stands for everyone that other does. Neither is a
// group. A team that s is, is looked up unless other is the same one.
func (s subject) covers(other subject, teams Teams) (yes, known bool) {
	if s.team != "" {
		if other.team != "" || other.prefix {
			return s.team == other.team, true
		}
		members, ok := teams.Members(s.team)
		for _, m := range members {
			if m == other.Principal {
				return true, true
			}
		}
		return false, ok
	}
	if other.team != "" || s.Type != other.Type {
		return false, true
	}
	if s.prefix {
		return strings.HasPrefix(other.Name, s.Name), true
	}
	return !other.prefix && s.Name == other.Name, true
}

// overlaps reports whether one principal could be both. Neither is a group or
// a team.
func (s subject) overlaps(other subject) bool {
	if s.Type != other.Type {
		return false
	}
	return (s.prefix && strings.HasPrefix(other.Name, s.Name)) || (other.prefix && strings.HasPrefix(s.Name, other.Name)) ||
		(!s.prefix && !other.prefix && s.Name == other.Name)
}

// noTeams knows no team.
type noTeams struct{}

func (noTeams) Members(string) ([]Principal, bool) { return nil, false }
