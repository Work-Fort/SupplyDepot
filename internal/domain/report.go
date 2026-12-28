// SPDX-License-Identifier: Apache-2.0

package domain

import (
	"path"
	"strings"
)

// WindowState is one limit window of an account now: the plan's percentage,
// and how much of it the projects account for. Percentages below 0 are not known.
type WindowState struct {
	Spec                      WindowSpec
	Known                     bool // a reading of the current window exists
	Current                   float64
	Reading                   float64
	ReadingAt                 int64
	Start, ResetsAt, lastSeen int64
	Local, Elsewhere          float64
	Fit                       Fit
	inferred                  bool // running as its responses show, though not read
	Reserve                   float64
	ReserveFollows            string // the window whose reserve this is, or ""
}

// Shown reports whether the window is worth showing.
func (w *WindowState) Shown() bool {
	return w.Spec.Show == ShowAlways || w.Known && (w.Spec.Show == ShowWhenRead || w.Current > 0)
}

// available reports whether the account has the window right now.
func (w *WindowState) available() bool { return w.Shown() || w.inferred }

// ReserveState is "none", "ok", "near" or "reached".
func (w *WindowState) ReserveState() string {
	line := 100 - w.Reserve
	switch {
	case w.Reserve < 0 || w.Current < 0:
		return "none"
	case w.Current >= line:
		return "reached"
	case w.Current >= line-5:
		return "near"
	}
	return "ok"
}

// WindowUsage is a project's use of one window, against its budget.
// Percentages below 0 are not known, or not set.
type WindowUsage struct {
	Percent, Budget float64
	BudgetFollows   string
	BudgetDefault   bool
	Reserve         string // "near", "reached", or "" when it doesn't hold the project
	ReserveRoom     float64
	Tokens          Tokens
}

func (u *WindowUsage) budgetState() string {
	switch {
	case u.Budget < 0 || u.Percent < 0:
		return "none"
	case u.Percent >= u.Budget:
		return "over"
	case u.Percent >= 0.8*u.Budget:
		return "near"
	}
	return "ok"
}

// State is "none", "ok", "near" or "over".
func (u *WindowUsage) State() string {
	if u.Reserve == "reached" {
		return "over"
	}
	state := u.budgetState()
	if u.Reserve == "near" && (state == "none" || state == "ok") {
		return "near"
	}
	return state
}

// ProjectUsage is one project's use of an account.
type ProjectUsage struct {
	Path, Name           string
	ReserveUser, Renamed bool
	Merged               []string
	LastActive           int64
	Total                Tokens
	Windows              map[string]*WindowUsage
	ByModel              map[string]*Tokens // in the primary window
}

// State is the worst of the project's windows.
func (p *ProjectUsage) State() string {
	severity := map[string]int{"none": 0, "ok": 1, "near": 2, "over": 3}
	worst := "none"
	for _, u := range p.Windows {
		if s := u.State(); severity[s] > severity[worst] {
			worst = s
		}
	}
	return worst
}

// Report is what an account's plan was used for.
type Report struct {
	Now               int64
	Provider, Account string
	Primary           string // the primary window's ID
	Windows           []*WindowState
	Projects          []*ProjectUsage
	merges            map[string]string // merged project to the one it ends up in
}

func within(dir, parent string) bool {
	return dir == parent || (len(dir) > len(parent) && strings.HasPrefix(dir, parent) && dir[len(parent)] == '/')
}

// find is the project that a directory belongs to: the one with the longest
// path that is the directory or one of its parents.
func (r *Report) find(directory string) *ProjectUsage {
	if directory == "" {
		return nil
	}
	directory = path.Clean(directory)
	var best *ProjectUsage
	length := 0
	consider := func(at string, p *ProjectUsage) {
		if within(directory, at) && (best == nil || len(at) > length) {
			best, length = p, len(at)
		}
	}
	byPath := make(map[string]*ProjectUsage, len(r.Projects))
	for _, p := range r.Projects {
		byPath[p.Path] = p
		consider(p.Path, p)
	}
	for _, merged := range sortedKeys(r.merges) {
		if p := byPath[r.merges[merged]]; p != nil {
			consider(merged, p)
		}
	}
	return best
}
