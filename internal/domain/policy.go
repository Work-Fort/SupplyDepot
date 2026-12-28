// SPDX-License-Identifier: Apache-2.0

package domain

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Capability is something that a caller may do.
type Capability string

// The capabilities. Readings set every pool's headroom, so pushing them needs
// more trust than pushing usage.
const (
	CapPush         Capability = "usage:push"
	CapRead         Capability = "usage:read"
	CapPushReadings Capability = "readings:push"
)

const (
	maxPolicyBytes   = 1 << 20
	maxPolicyEntries = 1000
)

// Policy says who may do what. Whoever no rule names may do nothing.
type Policy struct {
	groups map[string][]string
	rules  []policyRule
}

type policyRule struct{ principals, capabilities []string }

// ParsePolicy reads an allot-hub policy: JSON that may have comments and
// trailing commas.
func ParsePolicy(text string) (*Policy, error) {
	if len(text) > maxPolicyBytes {
		return nil, errors.New("it is too large")
	}
	var doc struct {
		Groups map[string][]string           `json:"groups"`
		Allot  *[]map[string]json.RawMessage `json:"allot"`
	}
	if err := json.Unmarshal(plainJSON(text), &doc); err != nil {
		return nil, err
	}
	if doc.Allot == nil {
		return nil, errors.New(`it has no "allot" list of rules`)
	}
	if len(*doc.Allot) > maxPolicyEntries || len(doc.Groups) > maxPolicyEntries {
		return nil, errors.New("it has too many entries")
	}
	p := &Policy{groups: doc.Groups}
	named := func(list []string) bool {
		return list != nil && len(list) <= maxPolicyEntries &&
			!slices.ContainsFunc(list, func(s string) bool { return strings.TrimSpace(s) == "" })
	}
	for name, members := range doc.Groups {
		if !named(members) {
			return nil, fmt.Errorf("groups.%s must be a list of names", name)
		}
	}
	for i, fields := range *doc.Allot {
		var r policyRule
		for field, value := range fields {
			var list *[]string
			switch field {
			case "principals":
				list = &r.principals
			case "capabilities":
				list = &r.capabilities
			default:
				return nil, fmt.Errorf("allot[%d]: no field %q in a rule", i, field)
			}
			if err := json.Unmarshal(value, list); err != nil {
				return nil, fmt.Errorf("allot[%d]: %w", i, err)
			}
		}
		if !named(r.principals) || !named(r.capabilities) {
			return nil, fmt.Errorf("allot[%d]: a rule needs a list of principals and one of capabilities", i)
		}
		for _, name := range r.principals {
			if group, ok := strings.CutPrefix(name, "group:"); ok && p.groups[group] == nil {
				return nil, fmt.Errorf("allot[%d]: no group %q", i, group)
			}
		}
		for _, c := range r.capabilities {
			if !slices.Contains([]Capability{"*", CapPush, CapRead, CapPushReadings}, Capability(c)) {
				return nil, fmt.Errorf("allot[%d]: no capability %q", i, c)
			}
		}
		p.rules = append(p.rules, r)
	}
	return p, nil
}

// Allows reports whether the machine name may use a capability.
func (p *Policy) Allows(name string, c Capability) bool {
	matches := func(pattern string) bool {
		if start, ok := strings.CutSuffix(pattern, "*"); ok {
			return strings.HasPrefix(name, start)
		}
		return pattern == name
	}
	return name != "" && slices.ContainsFunc(p.rules, func(r policyRule) bool {
		return (slices.Contains(r.capabilities, "*") || slices.Contains(r.capabilities, string(c))) &&
			slices.ContainsFunc(r.principals, func(entry string) bool {
				if group, ok := strings.CutPrefix(entry, "group:"); ok {
					return slices.ContainsFunc(p.groups[group], matches)
				}
				return matches(entry)
			})
	})
}

// plainJSON blanks out comments and trailing commas. What it can't make sense
// of stays, for the JSON reader to refuse.
func plainJSON(text string) []byte {
	out := []byte(text)
	blank := func(from, to int) {
		for i := from; i < to; i++ {
			if out[i] != '\n' {
				out[i] = ' '
			}
		}
	}
	comma, last := -1, byte(0) // the last comma after a value; the last character that counts
	for i := 0; i < len(text); {
		rest := text[i:]
		end := 0
		if strings.HasPrefix(rest, "//") {
			if end = strings.IndexByte(rest, '\n'); end < 0 {
				end = len(rest)
			}
		} else if strings.HasPrefix(rest, "/*") {
			end = max(0, strings.Index(rest[2:], "*/")+4)
			if end == 3 {
				end = 0 // it never closes
			}
		}
		if end > 0 {
			blank(i, i+end)
			i += end
			continue
		}
		c := text[i]
		i++
		switch c {
		case ' ', '\t', '\r', '\n':
			continue
		case '}', ']':
			if comma >= 0 {
				blank(comma, comma+1)
			}
		case '"':
			for i < len(text) && text[i] != '"' {
				if text[i] == '\\' {
					i++
				}
				i++
			}
			i++
		}
		if comma = -1; c == ',' && last != 0 && !strings.ContainsRune("[{,:", rune(last)) {
			comma = i - 1
		}
		last = c
	}
	return out
}

// ParseAliases reads the accounts' names in the fleet. Entries that aren't
// names are left out.
func ParseAliases(text string) Aliases {
	var doc map[string]any
	if json.Unmarshal([]byte(text), &doc) != nil {
		return nil
	}
	aliases := Aliases{}
	for from, to := range doc {
		if name, _ := to.(string); name != "" {
			aliases[from] = name
		}
	}
	return aliases
}

// ParseTokenCaps reads the caps of the token provider's accounts, by their
// names in the fleet. A document that isn't valid sets none.
func ParseTokenCaps(text string) map[string]TokenCap {
	if text == "" || len(text) > maxPolicyBytes {
		return nil
	}
	var doc map[string][]struct {
		Account string           `json:"account"`
		Windows map[string]int64 `json:"windows"`
	}
	in := json.NewDecoder(bytes.NewReader(plainJSON(text)))
	in.DisallowUnknownFields()
	if in.Decode(&doc) != nil || len(doc) != 1 || len(doc[TokenProvider]) > maxPolicyEntries {
		return nil
	}
	caps := map[string]TokenCap{}
	for _, entry := range doc[TokenProvider] {
		if len(entry.Windows) == 0 {
			return nil
		}
		for window, tokens := range entry.Windows {
			if (window != "5h" && window != "7d") || tokens <= 0 {
				return nil
			}
		}
		if _, twice := caps[entry.Account]; twice || strings.TrimSpace(entry.Account) == "" {
			return nil
		}
		caps[entry.Account] = TokenCap{InShort: entry.Windows["5h"], InLong: entry.Windows["7d"]}
	}
	return caps
}
