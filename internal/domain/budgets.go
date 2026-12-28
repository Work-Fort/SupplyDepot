// SPDX-License-Identifier: Apache-2.0

package domain

import (
	"encoding/json"
	"slices"
	"sort"
	"strings"
)

// Shares are percentages of the plan by window ID. A window without one
// follows the primary window's.
type Shares map[string]float64

// effective is the share that applies in a window, or -1.
func (s Shares) effective(window, primary string) float64 {
	if v, ok := s[window]; ok {
		return v
	}
	if v, ok := s[primary]; ok {
		return v
	}
	return -1
}

func (s Shares) follows(window, primary string) bool {
	_, own := s[window]
	_, leads := s[primary]
	return window != primary && !own && leads
}

// Budgets hold the projects to shares of the plan. FROM's usage counts under
// INTO when the two are merged.
type Budgets struct {
	projects     map[string]Shares
	byDefault    Shares
	reserve      Shares
	reserveUsers map[string]bool
	names        map[string]string
	merges       map[string]string
	order        []string // merged projects, oldest merge first
}

// ParseBudgets reads the budgets document. Entries that can't hold, such as a
// share out of range or a merge that closes a loop, are left out.
func ParseBudgets(text string) (*Budgets, error) {
	b := &Budgets{projects: map[string]Shares{}, reserveUsers: map[string]bool{},
		names: map[string]string{}, merges: map[string]string{}}
	if text == "" {
		return b, nil
	}
	var top any
	if err := json.Unmarshal([]byte(text), &top); err != nil {
		return nil, err
	}
	doc, _ := top.(map[string]any)
	object := func(v any) map[string]any { o, _ := v.(map[string]any); return o }
	list := func(v any) []any { l, _ := v.([]any); return l }
	shares := func(v any, valid func(float64) bool) Shares {
		s := Shares{}
		for window, percent := range object(v) {
			if n, ok := percent.(float64); ok && valid(n) {
				s[window] = n
			}
		}
		return s
	}
	for project, v := range object(doc["projects"]) {
		if s := shares(v, func(n float64) bool { return n >= 0 }); len(s) > 0 {
			b.projects[project] = s
		}
	}
	b.byDefault = shares(doc["default"], func(n float64) bool { return n > 0 && n <= 100 })
	b.reserve = shares(doc["reserve"], func(n float64) bool { return n > 0 && n < 100 })
	for _, v := range list(doc["reserveUsers"]) {
		if user, _ := v.(string); user != "" {
			b.reserveUsers[user] = true
		}
	}
	for project, v := range object(doc["names"]) {
		if name, _ := v.(string); strings.TrimSpace(name) != "" {
			b.names[project] = strings.TrimSpace(name)
		}
	}
	merges := object(doc["merges"])
	for _, from := range sortedKeys(merges) {
		into, _ := merges[from].(string)
		if into != "" && from != into && b.Resolve(into) != from {
			b.merges[from] = into
		}
	}
	for _, v := range list(doc["mergeOrder"]) {
		if from, _ := v.(string); b.merges[from] != "" && !slices.Contains(b.order, from) {
			b.order = append(b.order, from)
		}
	}
	for _, from := range sortedKeys(b.merges) {
		if !slices.Contains(b.order, from) {
			b.order = append(b.order, from)
		}
	}
	return b, nil
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// Resolve is the project that a path ends up in after every merge.
func (b *Budgets) Resolve(project string) string {
	for range len(b.merges) + 1 {
		into, ok := b.merges[project]
		if !ok {
			break
		}
		project = into
	}
	return project
}

// mergedInto lists the projects that end up in target, in the order they joined it.
func (b *Budgets) mergedInto(target string) []string {
	type member struct {
		name        string
		joined, own int
	}
	var found []member
	for from := range b.merges {
		joined, at := -1, from
		for range len(b.merges) + 1 {
			if at == target || b.merges[at] == "" {
				break
			}
			joined = max(joined, slices.Index(b.order, at))
			at = b.merges[at]
		}
		if at == target && from != target {
			found = append(found, member{from, joined, slices.Index(b.order, from)})
		}
	}
	sort.Slice(found, func(i, j int) bool {
		if found[i].joined != found[j].joined {
			return found[i].joined < found[j].joined
		}
		return found[i].own < found[j].own
	})
	names := make([]string, 0, len(found))
	for _, m := range found {
		names = append(names, m.name)
	}
	return names
}

// applied is the budget that holds a project, and whether it is the default one.
func (b *Budgets) applied(project string) (Shares, bool) {
	root := b.Resolve(project)
	if s := b.projects[root]; len(s) > 0 {
		return s, false
	}
	for _, m := range b.mergedInto(root) {
		if s := b.projects[m]; len(s) > 0 {
			return s, false
		}
	}
	return b.byDefault, len(b.byDefault) > 0
}

// isReserveUser reports whether a project, or one merged with it, may use the reserve.
func (b *Budgets) isReserveUser(project string) bool {
	root := b.Resolve(project)
	return b.reserveUsers[root] ||
		slices.ContainsFunc(b.mergedInto(root), func(m string) bool { return b.reserveUsers[m] })
}
