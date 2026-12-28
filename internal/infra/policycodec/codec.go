// SPDX-License-Identifier: Apache-2.0

// Package policycodec reads and writes policy documents as HuJSON: JSON that
// may have comments and trailing commas.
package policycodec

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/tailscale/hujson"

	"github.com/Work-Fort/SupplyDepot/internal/domain"
)

// Codec implements domain.PolicyCodec.
type Codec struct{}

var _ domain.PolicyCodec = Codec{}

// Parse implements domain.PolicyCodec.
func (Codec) Parse(text string) (domain.PolicyNode, error) {
	root, err := hujson.Parse([]byte(text))
	if err != nil {
		return nil, errors.New(strings.TrimPrefix(err.Error(), "hujson: "))
	}
	return node{&root}, nil
}

// node implements domain.PolicyNode.
type node struct{ v *hujson.Value }

func (n node) Offset() int { return n.v.StartOffset }

func (n node) Text() (string, bool) {
	if s, ok := n.v.Value.(hujson.Literal); ok && s.Kind() == '"' {
		return s.String(), true
	}
	return "", false
}

func (n node) Members() ([]domain.PolicyMember, bool) {
	o, ok := n.v.Value.(*hujson.Object)
	if !ok {
		return nil, false
	}
	out := make([]domain.PolicyMember, len(o.Members))
	for i := range o.Members {
		m := &o.Members[i]
		out[i] = domain.PolicyMember{Name: nameOf(m), NameNode: node{&m.Name}, Value: node{&m.Value}}
	}
	return out, true
}

func (n node) Elements() ([]domain.PolicyNode, bool) {
	a, ok := n.v.Value.(*hujson.Array)
	if !ok {
		return nil, false
	}
	out := make([]domain.PolicyNode, len(a.Elements))
	for i := range a.Elements {
		out[i] = node{&a.Elements[i]}
	}
	return out, true
}

func (n node) Decode() (value any, err error) {
	standard := n.v.Clone()
	standard.Standardize()
	err = json.Unmarshal(standard.Pack(), &value)
	return value, err
}

func nameOf(m *hujson.ObjectMember) string { return m.Name.Value.(hujson.Literal).String() }

// Update implements domain.PolicyCodec.
func (Codec) Update(d *domain.PolicyDocument, p domain.Policy) (string, error) {
	root, err := hujson.Parse([]byte(d.Text()))
	if err != nil {
		return "", err
	}
	o, ok := root.Value.(*hujson.Object)
	if !ok {
		return "", errors.New("the policy document isn't an object")
	}
	changed := false
	set := func(key string, empty bool, make func(old *hujson.Value) (hujson.ValueTrimmed, error)) error {
		i := slices.IndexFunc(o.Members, func(m hujson.ObjectMember) bool { return nameOf(&m) == key })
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
	if !slices.EqualFunc(p.Groups, d.Policy.Groups, func(a, b domain.PolicyGroup) bool {
		return a.Name == b.Name && slices.Equal(a.Members, b.Members)
	}) {
		if err := set(domain.PolicyKeyGroups, len(p.Groups) == 0, func(old *hujson.Value) (hujson.ValueTrimmed, error) {
			was, _ := old.Value.(*hujson.Object)
			groups := &hujson.Object{}
			if was != nil {
				groups.AfterExtra = was.AfterExtra
			}
			for _, g := range p.Groups {
				i := slices.IndexFunc(d.Policy.Groups, func(o domain.PolicyGroup) bool { return o.Name == g.Name })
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
	if !slices.EqualFunc(p.Rules, d.Policy.Rules, domain.PolicyRule.Equal) {
		if err := set(domain.PolicyKeyRules, false, func(old *hujson.Value) (hujson.ValueTrimmed, error) {
			was := old.Value.(*hujson.Array)
			rules, used := &hujson.Array{AfterExtra: was.AfterExtra}, map[int]bool{}
			for _, rule := range p.Rules {
				same := -1
				for i, o := range d.Policy.Rules {
					if !used[i] && o.Equal(rule) {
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
				if i := slices.IndexFunc(d.Policy.Rules, func(o domain.PolicyRule) bool { return o.ID != "" && o.ID == rule.ID }); i >= 0 {
					v.BeforeExtra, v.AfterExtra = was.Elements[i].BeforeExtra, was.Elements[i].AfterExtra
				}
				rules.Elements = append(rules.Elements, v)
			}
			return rules, nil
		}); err != nil {
			return "", err
		}
	}
	if !slices.EqualFunc(p.Tests, d.Policy.Tests, domain.PolicyTest.Equal) {
		if err := set(domain.PolicyKeyTests, len(p.Tests) == 0, func(*hujson.Value) (hujson.ValueTrimmed, error) {
			v, err := toValue(p.Tests)
			return v.Value, err
		}); err != nil {
			return "", err
		}
	}
	if !changed {
		return d.Text(), nil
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

// Comments implements domain.PolicyCodec.
func (Codec) Comments(text string) (n int) {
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
