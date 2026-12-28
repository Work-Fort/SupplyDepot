// SPDX-License-Identifier: Apache-2.0

package domain

import (
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
)

// EmptyPolicy is the document in force until one is saved. It allows nothing.
const EmptyPolicy = "{\n\t\"groups\": {},\n\t\"allot\": [],\n}\n"

// The keys of a document that are this service's. Any others are kept as they
// are: a permissions.hujson may be shared with other services.
const (
	PolicyKeyGroups = "groups"
	PolicyKeyRules  = "allot"
	PolicyKeyTests  = "tests"
)

// PolicyIssue is a problem in a policy document.
type PolicyIssue struct {
	Warning bool // doesn't keep the document from being saved
	Code    string
	Path    string // as in workfort.policy.v1: "rules[2].grants[0].permission"
	Message string
	Line    int // from 1; 0 when not known
	Column  int
}

// PolicyDocument is a policy and the text it was read from: JSON that may have
// comments and trailing commas.
type PolicyDocument struct {
	Policy Policy
	text   string
	other  map[string]any // what the keys that aren't this service's hold
}

// Text is the document as it was written.
func (d *PolicyDocument) Text() string { return d.text }

// ErrPolicyDocument means that a document has errors.
var ErrPolicyDocument = errors.New("the policy document has errors")

type policyReader struct {
	text   string
	issues []PolicyIssue
}

func (r *policyReader) add(at PolicyNode, warning bool, code, path, format string, args ...any) {
	issue := PolicyIssue{Warning: warning, Code: code, Path: path, Message: fmt.Sprintf(format, args...)}
	if at != nil && at.Offset() <= len(r.text) {
		before := r.text[:at.Offset()]
		issue.Line = strings.Count(before, "\n") + 1
		issue.Column = at.Offset() - (strings.LastIndexByte(before, '\n') + 1) + 1
	}
	r.issues = append(r.issues, issue)
}

func (r *policyReader) bad(at PolicyNode, code, path, format string, args ...any) {
	r.add(at, false, code, path, format, args...)
}

const codeSyntax = "syntax"

// ReadPolicy reads a document and checks it. With an issue that isn't a
// warning there is no document, and the error is ErrPolicyDocument.
func ReadPolicy(codec PolicyCodec, text string) (*PolicyDocument, []PolicyIssue, error) {
	r := &policyReader{text: text}
	d := r.document(codec)
	if slices.ContainsFunc(r.issues, func(i PolicyIssue) bool { return !i.Warning }) {
		return nil, r.issues, ErrPolicyDocument
	}
	return d, r.issues, nil
}

func (r *policyReader) document(codec PolicyCodec) *PolicyDocument {
	if len(r.text) > maxPolicyBytes {
		r.bad(nil, codeSyntax, "", "the document is larger than %d bytes", maxPolicyBytes)
		return nil
	}
	root, err := codec.Parse(r.text)
	if err != nil {
		r.bad(nil, codeSyntax, "", "%s", err)
		return nil
	}
	d := &PolicyDocument{text: r.text, other: map[string]any{}}
	members := r.members(root, "")
	if members[PolicyKeyRules] == nil {
		r.bad(root, codeSyntax, "", "it has no %q list of rules", PolicyKeyRules)
		return nil
	}
	for name, v := range members {
		if name != PolicyKeyGroups && name != PolicyKeyRules && name != PolicyKeyTests {
			value, err := v.Decode()
			if err != nil {
				r.bad(v, codeSyntax, name, "%v", err)
			}
			d.other[name] = value
		}
	}
	if v := members[PolicyKeyGroups]; v != nil {
		r.groups(v, &d.Policy)
	}
	for i, v := range r.elements(members[PolicyKeyRules], "rules") {
		r.rule(i, v, &d.Policy)
	}
	if v := members[PolicyKeyTests]; v != nil {
		for i, v := range r.elements(v, "tests") {
			r.test(i, v, &d.Policy)
		}
	}
	return d
}

// members reads an object whose names must all differ.
func (r *policyReader) members(v PolicyNode, path string) map[string]PolicyNode {
	list, ok := v.Members()
	if !ok {
		r.bad(v, codeSyntax, path, "want an object")
		return nil
	}
	out := map[string]PolicyNode{}
	for _, m := range list {
		if out[m.Name] != nil {
			r.bad(m.NameNode, codeSyntax, path, "%q is there twice", m.Name)
		}
		out[m.Name] = m.Value
	}
	return out
}

func (r *policyReader) elements(v PolicyNode, path string) []PolicyNode {
	list, ok := v.Elements()
	if !ok {
		r.bad(v, codeSyntax, path, "want a list")
		return nil
	}
	if len(list) > maxPolicyEntries {
		r.bad(v, codeSyntax, path, "it has more than %d entries", maxPolicyEntries)
		return nil
	}
	return list
}

func (r *policyReader) str(v PolicyNode, path string) string {
	if s, ok := v.Text(); ok {
		return s
	}
	r.bad(v, codeSyntax, path, "want a string")
	return ""
}

// strings reads a list, and calls check with each of its strings.
func (r *policyReader) strings(v PolicyNode, path string, check func(v PolicyNode, s, path string)) []string {
	out := []string{}
	for i, v := range r.elements(v, path) {
		at := fmt.Sprintf("%s[%d]", path, i)
		before := len(r.issues)
		s := r.str(v, at)
		if len(r.issues) == before {
			check(v, s, at)
		}
		out = append(out, s)
	}
	return out
}

func (r *policyReader) groups(v PolicyNode, p *Policy) {
	members := r.members(v, "groups")
	if len(members) > maxPolicyEntries {
		r.bad(v, codeSyntax, "groups", "there are more than %d groups", maxPolicyEntries)
		return
	}
	list, _ := v.Members()
	for i, m := range list {
		g := PolicyGroup{Name: m.Name}
		path := fmt.Sprintf("groups[%d]", i)
		if strings.TrimSpace(g.Name) != g.Name || g.Name == "" {
			r.bad(m.NameNode, "invalid_pattern", path+".name", "a group needs a name")
		}
		g.Members = r.strings(m.Value, path+".members", func(v PolicyNode, s, path string) {
			if who, err := parseSubject(s); err != nil {
				r.bad(v, "invalid_pattern", path, "%q: %v", s, err)
			} else if who.group != "" {
				r.bad(v, "invalid_pattern", path, "a group can't be in a group")
			}
		})
		p.Groups = append(p.Groups, g)
	}
}

func (r *policyReader) rule(i int, v PolicyNode, p *Policy) {
	path := fmt.Sprintf("rules[%d]", i)
	members := r.members(v, path)
	var rule PolicyRule
	for name, v := range members {
		switch name {
		case "id":
			rule.ID = r.str(v, path+".id")
			if slices.ContainsFunc(p.Rules, func(other PolicyRule) bool { return rule.ID != "" && other.ID == rule.ID }) {
				r.bad(v, codeSyntax, path+".id", "there is another rule %q", rule.ID)
			}
		case "description":
			rule.Description = r.str(v, path+".description")
		case "principals":
			rule.Principals = r.strings(v, path+".principals", func(v PolicyNode, s, path string) {
				if who, err := parseSubject(s); err != nil {
					r.bad(v, "invalid_pattern", path, "%q: %v", s, err)
				} else if who.group != "" && !slices.ContainsFunc(p.Groups, func(g PolicyGroup) bool { return g.Name == who.group }) {
					r.bad(v, "unknown_group", path, "there is no group %q", who.group)
				}
			})
			if len(rule.Principals) == 0 {
				r.add(v, true, "empty_principals", path+".principals", "the rule names nobody")
			}
		case "capabilities":
			rule.Capabilities = r.strings(v, path+".grants", func(v PolicyNode, s, path string) {
				if !slices.ContainsFunc(capabilities, func(c CapabilityInfo) bool { return c.named(s) }) {
					r.bad(v, "unknown_permission", path+".permission", "there is no permission %q", s)
				}
				r.alias(v, s, path+".permission")
			})
		default:
			r.bad(v, codeSyntax, path, "a rule has no field %q", name)
		}
	}
	if members != nil && (members["principals"] == nil || members["capabilities"] == nil) {
		r.bad(v, codeSyntax, path, "a rule needs a list of principals and one of capabilities")
	}
	p.Rules = append(p.Rules, rule)
}

func (r *policyReader) alias(v PolicyNode, s, path string) {
	if c, ok := FindCapability(s); ok && string(c.Name) != s {
		r.add(v, true, "alias", path, "%s is an older name of %s", s, c.Name)
	}
}

func (r *policyReader) test(i int, v PolicyNode, p *Policy) {
	path := fmt.Sprintf("tests[%d]", i)
	members := r.members(v, path)
	var test PolicyTest
	known := func(v PolicyNode, s, path string) {
		if _, ok := FindCapability(s); !ok {
			r.bad(v, "unknown_permission", path, "there is no permission %q", s)
		}
		r.alias(v, s, path)
	}
	for name, v := range members {
		switch name {
		case "name":
			test.Name = r.str(v, path+".name")
		case "principal":
			test.Principal = r.str(v, path+".principal")
			if _, err := ParsePolicyPrincipal(test.Principal); err != nil {
				r.bad(v, "invalid_pattern", path+".principal", "%q: %v", test.Principal, err)
			}
		case "resource":
			if len(r.members(v, path+".resource")) > 0 {
				r.bad(v, "unknown_scope_key", path+".resource", "permissions here have no scope")
			}
		case "allow":
			test.Allow = r.strings(v, path+".allow", known)
		case "deny":
			test.Deny = r.strings(v, path+".deny", known)
		default:
			r.bad(v, codeSyntax, path, "a test has no field %q", name)
		}
	}
	if members != nil && members["principal"] == nil {
		r.bad(v, codeSyntax, path, "a test needs a principal")
	}
	p.Tests = append(p.Tests, test)
}

// AdoptHubPolicy turns the policy of an allot-hub into one of this service
// that allows the same. There "*" was every capability that existed; here it
// is also the right to change the policy, which nobody was given.
func AdoptHubPolicy(codec PolicyCodec, text string) (string, error) {
	d, issues, err := ReadPolicy(codec, text)
	if err != nil {
		i := slices.IndexFunc(issues, func(i PolicyIssue) bool { return !i.Warning })
		return "", fmt.Errorf("%w: %s %s", err, issues[i].Path, issues[i].Message)
	}
	p := d.Policy
	p.Rules = slices.Clone(p.Rules)
	for i, r := range p.Rules {
		if slices.Contains(r.Capabilities, "*") {
			p.Rules[i].Capabilities = []string{string(CapPush), string(CapPushReadings), string(CapRead)}
		}
	}
	return codec.Update(d, p)
}

// NeedsPolicyAdmin says why only a policy admin may turn the document into
// next, or "" when a delegated admin, caller, may do so. Those can't touch a
// privileged permission, a rule or group that applies to any admin before or
// after, an assertion, or what isn't this service's.
func (d *PolicyDocument) NeedsPolicyAdmin(next *PolicyDocument, caller Principal, supers []Principal, teams Teams) string {
	before, after := NewRulebook(d.Policy, supers, teams), NewRulebook(next.Policy, supers, teams)
	if !maps.EqualFunc(d.other, next.other, func(a, b any) bool { return reflect.DeepEqual(a, b) }) {
		return "it changes settings other than groups and rules"
	}
	kept := slices.Clone(next.Policy.Tests)
	for _, t := range d.Policy.Tests {
		i := slices.IndexFunc(kept, t.Equal)
		if i < 0 {
			return "it changes or removes a test"
		}
		kept = slices.Delete(kept, i, i+1)
	}

	admins := []subject{{Principal: caller}}
	for _, p := range supers {
		admins = append(admins, subject{Principal: p})
	}
	for _, b := range []*Rulebook{before, after} {
		for _, r := range b.rules {
			if !slices.ContainsFunc(r.capabilities, func(grant string) bool { return gives(grant, CapPolicyOperate) }) {
				continue
			}
			for _, entry := range r.principals {
				for _, s := range b.members(entry) {
					people, known := b.expand(s)
					if !known {
						return "an admin is named by team:" + s.team + ", whose members aren't known now"
					}
					admins = append(admins, people...)
				}
			}
		}
	}
	// touches says why a change to something that applies to these entries isn't
	// a delegated admin's.
	touches := func(b *Rulebook, what string, entries []string) string {
		for _, entry := range entries {
			s, err := parseSubject(entry)
			if err != nil {
				continue
			}
			for _, m := range b.members(s) {
				people, known := b.expand(m)
				if !known {
					return what + " names team:" + m.team + ", whose members aren't known now"
				}
				for _, one := range people {
					if slices.ContainsFunc(admins, one.overlaps) {
						return what + " applies to an admin"
					}
				}
			}
		}
		return ""
	}

	changedRules := func(b *Rulebook, from, to []PolicyRule) string {
		rest := slices.Clone(to)
		for i, r := range from {
			if at := slices.IndexFunc(rest, r.Equal); at >= 0 {
				rest = slices.Delete(rest, at, at+1)
				continue
			}
			what := "the rule " + ruleName(i, r)
			if slices.ContainsFunc(r.Capabilities, privileged) {
				return what + " gives a privileged permission"
			}
			if why := touches(b, what, r.Principals); why != "" {
				return why
			}
		}
		return ""
	}
	changedGroups := func(b *Rulebook, from, to []PolicyGroup) string {
		for _, g := range from {
			if slices.ContainsFunc(to, func(o PolicyGroup) bool { return o.Name == g.Name && slices.Equal(o.Members, g.Members) }) {
				continue
			}
			what := "the group " + g.Name
			for _, r := range b.rules {
				if slices.ContainsFunc(r.capabilities, privileged) &&
					slices.ContainsFunc(r.principals, func(s subject) bool { return s.group == g.Name }) {
					return what + " has a privileged permission"
				}
			}
			if why := touches(b, what, g.Members); why != "" {
				return why
			}
		}
		return ""
	}
	for _, why := range []string{
		changedRules(before, d.Policy.Rules, next.Policy.Rules), changedRules(after, next.Policy.Rules, d.Policy.Rules),
		changedGroups(before, d.Policy.Groups, next.Policy.Groups), changedGroups(after, next.Policy.Groups, d.Policy.Groups),
	} {
		if why != "" {
			return why
		}
	}
	return ""
}
