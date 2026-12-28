// SPDX-License-Identifier: Apache-2.0

package domain

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/tailscale/hujson"
)

// EmptyPolicy is the document in force until one is saved. It allows nothing.
const EmptyPolicy = "{\n\t\"groups\": {},\n\t\"allot\": [],\n}\n"

// The keys of a document that are this service's. All others are kept as they
// are: a permissions.hujson may be shared with other services.
const (
	keyGroups = "groups"
	keyRules  = "allot"
	keyTests  = "tests"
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
	root   hujson.Value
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

func (r *policyReader) add(at *hujson.Value, warning bool, code, path, format string, args ...any) {
	issue := PolicyIssue{Warning: warning, Code: code, Path: path, Message: fmt.Sprintf(format, args...)}
	if at != nil && at.StartOffset <= len(r.text) {
		before := r.text[:at.StartOffset]
		issue.Line = strings.Count(before, "\n") + 1
		issue.Column = at.StartOffset - (strings.LastIndexByte(before, '\n') + 1) + 1
	}
	r.issues = append(r.issues, issue)
}

func (r *policyReader) bad(at *hujson.Value, code, path, format string, args ...any) {
	r.add(at, false, code, path, format, args...)
}

const codeSyntax = "syntax"

// ReadPolicy reads a document and checks it. With an issue that isn't a
// warning there is no document, and the error is ErrPolicyDocument.
func ReadPolicy(text string) (*PolicyDocument, []PolicyIssue, error) {
	r := &policyReader{text: text}
	d := r.document()
	if slices.ContainsFunc(r.issues, func(i PolicyIssue) bool { return !i.Warning }) {
		return nil, r.issues, ErrPolicyDocument
	}
	return d, r.issues, nil
}

func (r *policyReader) document() *PolicyDocument {
	if len(r.text) > maxPolicyBytes {
		r.bad(nil, codeSyntax, "", "the document is larger than %d bytes", maxPolicyBytes)
		return nil
	}
	root, err := hujson.Parse([]byte(r.text))
	if err != nil {
		r.bad(nil, codeSyntax, "", "%s", strings.TrimPrefix(err.Error(), "hujson: "))
		return nil
	}
	d := &PolicyDocument{text: r.text, root: root, other: map[string]any{}}
	members := r.members(&root, "")
	if members[keyRules] == nil {
		r.bad(&root, codeSyntax, "", "it has no %q list of rules", keyRules)
		return nil
	}
	for name, v := range members {
		if name != keyGroups && name != keyRules && name != keyTests {
			standard := v.Clone()
			standard.Standardize()
			var value any
			if err := json.Unmarshal(standard.Pack(), &value); err != nil {
				r.bad(v, codeSyntax, name, "%v", err)
			}
			d.other[name] = value
		}
	}
	if v := members[keyGroups]; v != nil {
		r.groups(v, &d.Policy)
	}
	for i, v := range r.elements(members[keyRules], "rules") {
		r.rule(i, v, &d.Policy)
	}
	if v := members[keyTests]; v != nil {
		for i, v := range r.elements(v, "tests") {
			r.test(i, v, &d.Policy)
		}
	}
	return d
}

// members reads an object whose names must all differ.
func (r *policyReader) members(v *hujson.Value, path string) map[string]*hujson.Value {
	o, ok := v.Value.(*hujson.Object)
	if !ok {
		r.bad(v, codeSyntax, path, "want an object")
		return nil
	}
	out := map[string]*hujson.Value{}
	for i := range o.Members {
		m := &o.Members[i]
		name := m.Name.Value.(hujson.Literal).String()
		if out[name] != nil {
			r.bad(&m.Name, codeSyntax, path, "%q is there twice", name)
		}
		out[name] = &m.Value
	}
	return out
}

func (r *policyReader) elements(v *hujson.Value, path string) []*hujson.Value {
	a, ok := v.Value.(*hujson.Array)
	if !ok {
		r.bad(v, codeSyntax, path, "want a list")
		return nil
	}
	if len(a.Elements) > maxPolicyEntries {
		r.bad(v, codeSyntax, path, "it has more than %d entries", maxPolicyEntries)
		return nil
	}
	out := make([]*hujson.Value, len(a.Elements))
	for i := range a.Elements {
		out[i] = &a.Elements[i]
	}
	return out
}

func (r *policyReader) str(v *hujson.Value, path string) string {
	if s, ok := v.Value.(hujson.Literal); ok && s.Kind() == '"' {
		return s.String()
	}
	r.bad(v, codeSyntax, path, "want a string")
	return ""
}

// strings reads a list, and calls check with each of its strings.
func (r *policyReader) strings(v *hujson.Value, path string, check func(v *hujson.Value, s, path string)) []string {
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

func (r *policyReader) groups(v *hujson.Value, p *Policy) {
	members := r.members(v, "groups")
	if len(members) > maxPolicyEntries {
		r.bad(v, codeSyntax, "groups", "there are more than %d groups", maxPolicyEntries)
		return
	}
	o, ok := v.Value.(*hujson.Object)
	if !ok {
		return
	}
	for i := range o.Members {
		m := &o.Members[i]
		g := PolicyGroup{Name: m.Name.Value.(hujson.Literal).String()}
		path := fmt.Sprintf("groups[%d]", i)
		if strings.TrimSpace(g.Name) != g.Name || g.Name == "" {
			r.bad(&m.Name, "invalid_pattern", path+".name", "a group needs a name")
		}
		g.Members = r.strings(&m.Value, path+".members", func(v *hujson.Value, s, path string) {
			if who, err := parseSubject(s); err != nil {
				r.bad(v, "invalid_pattern", path, "%q: %v", s, err)
			} else if who.group != "" {
				r.bad(v, "invalid_pattern", path, "a group can't be in a group")
			}
		})
		p.Groups = append(p.Groups, g)
	}
}

func (r *policyReader) rule(i int, v *hujson.Value, p *Policy) {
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
			rule.Principals = r.strings(v, path+".principals", func(v *hujson.Value, s, path string) {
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
			rule.Capabilities = r.strings(v, path+".grants", func(v *hujson.Value, s, path string) {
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

func (r *policyReader) alias(v *hujson.Value, s, path string) {
	if c, ok := FindCapability(s); ok && string(c.Name) != s {
		r.add(v, true, "alias", path, "%s is an older name of %s", s, c.Name)
	}
}

func (r *policyReader) test(i int, v *hujson.Value, p *Policy) {
	path := fmt.Sprintf("tests[%d]", i)
	members := r.members(v, path)
	var test PolicyTest
	known := func(v *hujson.Value, s, path string) {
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

// With returns the document's text with p for its groups, rules and tests.
// Everything else stays, and so do the comments in and above a group or rule
// that is the same, and those above one that has the same name or ID. p isn't
// checked; ReadPolicy does that with the text.
func (d *PolicyDocument) With(p Policy) (string, error) {
	root := d.root.Clone()
	o := root.Value.(*hujson.Object)
	changed := false
	set := func(key string, empty bool, make func(old *hujson.Value) (hujson.ValueTrimmed, error)) error {
		i := slices.IndexFunc(o.Members, func(m hujson.ObjectMember) bool { return m.Name.Value.(hujson.Literal).String() == key })
		if i < 0 {
			if empty {
				return nil
			}
			o.Members = append(o.Members, hujson.ObjectMember{Name: hujson.Value{Value: hujson.String(key)}})
			i = len(o.Members) - 1
		}
		v, err := make(&o.Members[i].Value)
		if err == nil {
			o.Members[i].Value.Value, changed = v, true
		}
		return err
	}
	if !slices.EqualFunc(p.Groups, d.Policy.Groups, func(a, b PolicyGroup) bool {
		return a.Name == b.Name && slices.Equal(a.Members, b.Members)
	}) {
		if err := set(keyGroups, len(p.Groups) == 0, func(old *hujson.Value) (hujson.ValueTrimmed, error) {
			was, _ := old.Value.(*hujson.Object)
			groups := &hujson.Object{}
			if was != nil {
				groups.AfterExtra = was.AfterExtra
			}
			for _, g := range p.Groups {
				i := slices.IndexFunc(d.Policy.Groups, func(o PolicyGroup) bool { return o.Name == g.Name })
				if i >= 0 && slices.Equal(d.Policy.Groups[i].Members, g.Members) {
					groups.Members = append(groups.Members, was.Members[i])
					continue
				}
				v, err := toValue(g.Members)
				if err != nil {
					return nil, err
				}
				m := hujson.ObjectMember{Name: hujson.Value{Value: hujson.String(g.Name)}, Value: v}
				if i >= 0 {
					m.Name.BeforeExtra, m.Value.AfterExtra = was.Members[i].Name.BeforeExtra, was.Members[i].Value.AfterExtra
				}
				groups.Members = append(groups.Members, m)
			}
			return groups, nil
		}); err != nil {
			return "", err
		}
	}
	if !slices.EqualFunc(p.Rules, d.Policy.Rules, PolicyRule.equal) {
		if err := set(keyRules, false, func(old *hujson.Value) (hujson.ValueTrimmed, error) {
			was := old.Value.(*hujson.Array)
			rules, used := &hujson.Array{AfterExtra: was.AfterExtra}, map[int]bool{}
			for _, rule := range p.Rules {
				same := -1
				for i, o := range d.Policy.Rules {
					if !used[i] && o.equal(rule) {
						same = i
						break
					}
				}
				if same >= 0 {
					used[same] = true
					rules.Elements = append(rules.Elements, was.Elements[same])
					continue
				}
				v, err := toValue(rule)
				if err != nil {
					return nil, err
				}
				if i := slices.IndexFunc(d.Policy.Rules, func(o PolicyRule) bool { return o.ID != "" && o.ID == rule.ID }); i >= 0 {
					v.BeforeExtra, v.AfterExtra = was.Elements[i].BeforeExtra, was.Elements[i].AfterExtra
				}
				rules.Elements = append(rules.Elements, v)
			}
			return rules, nil
		}); err != nil {
			return "", err
		}
	}
	if !slices.EqualFunc(p.Tests, d.Policy.Tests, PolicyTest.equal) {
		if err := set(keyTests, len(p.Tests) == 0, func(*hujson.Value) (hujson.ValueTrimmed, error) {
			v, err := toValue(p.Tests)
			return v.Value, err
		}); err != nil {
			return "", err
		}
	}
	if !changed {
		return d.text, nil
	}
	root.Format()
	return string(root.Pack()), nil
}

func toValue(v any) (hujson.Value, error) {
	if list, ok := v.([]string); ok && list == nil {
		v = []string{}
	}
	text, err := json.Marshal(v)
	if err != nil {
		return hujson.Value{}, err
	}
	return hujson.Parse(text)
}

// Comments counts the comments in a document.
func Comments(text string) (n int) {
	for i := 0; i < len(text); i++ {
		switch {
		case text[i] == '"':
			for i++; i < len(text) && text[i] != '"'; i++ {
				if text[i] == '\\' {
					i++
				}
			}
		case strings.HasPrefix(text[i:], "//"):
			n++
			end := strings.IndexByte(text[i:], '\n')
			if end < 0 {
				return n
			}
			i += end
		case strings.HasPrefix(text[i:], "/*"):
			n++
			end := strings.Index(text[i+2:], "*/")
			if end < 0 {
				return n
			}
			i += end + 3
		}
	}
	return n
}

// AdoptHubPolicy turns the policy of an allot-hub into one of this service
// that allows the same. There "*" was every capability that existed; here it
// is also the right to change the policy, which nobody was given.
func AdoptHubPolicy(text string) (string, error) {
	d, issues, err := ReadPolicy(text)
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
	return d.With(p)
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
		i := slices.IndexFunc(kept, t.equal)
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
			if at := slices.IndexFunc(rest, r.equal); at >= 0 {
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
