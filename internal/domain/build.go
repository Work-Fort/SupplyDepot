// SPDX-License-Identifier: Apache-2.0

package domain

import (
	"cmp"
	"maps"
	"slices"
	"sort"
	"strings"
)

// ReportRows is how far back a report reads responses, and ReportReadings how
// far back it reads the plan's percentages.
const (
	ReportRows     = 31 * Day
	ReportReadings = 30 * Day
	fitLasts       = 5 * 60 * 1000
)

// UsageRow is one response of the account that a report is about.
type UsageRow struct {
	At                     int64
	Project, Model, Family string
	Tokens                 Tokens
	Units                  float64
}

// ProjectTotal is what a project used of an account over all time.
type ProjectTotal struct {
	Project    string
	Tokens     Tokens
	LastActive int64
}

// ReportInput is what a report is worked out from.
type ReportInput struct {
	Provider Provider
	Account  string
	Now      int64
	Budgets  *Budgets
	Rows     []*UsageRow          // of the last ReportRows, oldest first
	Readings map[string][]Reading // credible ones of the last ReportReadings, by window
	// Totals list the projects used before Rows begin too.
	Totals []ProjectTotal
	// Directory is held to the budgets even when nothing was used there.
	Directory string
	// Memory is what the last report left, by window. BuildReport changes it.
	Memory map[string]*WindowMemory
}

type builder struct {
	ReportInput
	primary  string
	projects map[string]*ProjectUsage
}

// BuildReport works out each project's share of an account's plan. The second
// result says that a fit was so far off that the provider's shares, of every
// account, must be forgotten; those in Memory already are.
func BuildReport(in ReportInput) (*Report, bool) {
	b := &builder{ReportInput: in, primary: in.Provider.Primary(), projects: map[string]*ProjectUsage{}}
	for _, t := range in.Totals {
		p := b.project(in.Budgets.Resolve(t.Project))
		p.Total.Add(t.Tokens)
		p.LastActive = max(p.LastActive, t.LastActive)
	}
	for _, into := range in.Budgets.merges {
		b.project(in.Budgets.Resolve(into))
	}
	for name := range in.Budgets.names {
		b.project(in.Budgets.Resolve(name))
	}
	for name := range in.Budgets.projects {
		b.project(in.Budgets.Resolve(name))
	}
	for i := range in.Rows {
		b.project(in.Budgets.Resolve(in.Rows[i].Project))
	}
	if in.Directory != "" && !b.covered(in.Directory) {
		b.project(in.Directory)
	}

	report := &Report{Now: in.Now, Provider: in.Provider.ID, Account: in.Account, Primary: b.primary,
		merges: map[string]string{}}
	for from := range in.Budgets.merges {
		report.merges[from] = in.Budgets.Resolve(from)
	}
	forget := false
	for _, spec := range in.Provider.Windows {
		w := &WindowState{Spec: spec, Current: -1, Reading: -1, Reserve: -1}
		if b.window(w) {
			forget = true
		}
		report.Windows = append(report.Windows, w)
	}
	for _, p := range b.projects {
		report.Projects = append(report.Projects, p)
	}
	slices.SortFunc(report.Projects, func(x, y *ProjectUsage) int {
		a, b := x.Windows[b.primary], y.Windows[b.primary]
		return cmp.Or(cmp.Compare(b.Percent, a.Percent), cmp.Compare(b.Tokens.Units(), a.Tokens.Units()),
			cmp.Compare(y.LastActive, x.LastActive), cmp.Compare(x.Path, y.Path))
	})
	return report, forget
}

// project returns the usage of a resolved project, listing it if needed.
func (b *builder) project(path string) *ProjectUsage {
	p := b.projects[path]
	if p == nil {
		p = &ProjectUsage{Path: path, Name: b.Budgets.names[path], ReserveUser: b.Budgets.isReserveUser(path),
			Merged: b.Budgets.mergedInto(path), Windows: map[string]*WindowUsage{}, ByModel: map[string]*Tokens{}}
		p.Renamed = p.Name != ""
		if !p.Renamed {
			p.Name = path[strings.LastIndex(path, "/")+1:]
		}
		b.projects[path] = p
	}
	return p
}

// covered reports whether a known project, or a merged path, contains directory.
func (b *builder) covered(directory string) bool {
	for path := range b.projects {
		if within(directory, path) {
			return true
		}
	}
	for from := range b.Budgets.merges {
		if within(directory, from) {
			return true
		}
	}
	return false
}

// window fills in w and every project's use of it.
func (b *builder) window(w *WindowState) (forget bool) {
	id, readings := w.Spec.ID, b.Readings[w.Spec.ID]
	memory := b.Memory[id]
	if memory.FitAt == 0 || b.Now-memory.FitAt >= fitLasts || b.Now < memory.FitAt || memory.Fit.Window == "" {
		fit := newFit(&w.Spec, b.Provider.Prices, readings, b.Rows)
		if memory.FitAt > 0 && b.Now-memory.FitAt <= w.Spec.Length && memory.Fit.movedMaterially(&fit) {
			forget = true
			for _, m := range b.Memory {
				m.Shares = HeldShares{}
			}
		}
		memory.Fit, memory.FitAt = fit, b.Now
	}
	w.Fit = memory.Fit
	w.read(readings, b.Now)
	if !w.Known && w.Spec.OnUse && len(readings) > 0 {
		w.Start = b.startOfUse(w)
		if w.Start <= b.Now {
			// It still resets a length later, though no reading says so.
			w.ResetsAt = w.Start + w.Spec.Length
			w.inferred = b.Now-w.lastSeen <= 2*w.Spec.Length
		}
	}

	for _, p := range b.projects {
		p.Windows[id] = &WindowUsage{Percent: -1, Budget: -1, ReserveRoom: -1}
	}
	tracked := w.ResetsAt > 0
	var before HeldShares
	if tracked {
		before = memory.Shares
	}
	// Held counts were made from the held window's start.
	unitsFrom := w.Start
	if before.Start > 0 && near(before.Start, w.Start) {
		unitsFrom = before.Start
	}
	estimate, original := map[string]float64{}, map[string]float64{}
	units := map[string]map[string]float64{}
	local, sinceReading := 0.0, 0.0
	from := min(unitsFrom, w.Start)
	first := sort.Search(len(b.Rows), func(i int) bool { return b.Rows[i].At >= from })
	for i := first; i < len(b.Rows); i++ {
		r := b.Rows[i]
		if r.At > b.Now {
			break
		}
		if !w.Spec.Counts(r.Family) {
			continue
		}
		if r.At >= unitsFrom {
			if units[r.Project] == nil {
				units[r.Project] = map[string]float64{}
			}
			units[r.Project][r.Family] += r.Units
		}
		if r.At < w.Start {
			continue
		}
		percent := w.Fit.percentFor(r.Family, r.Units, b.Provider.Prices)
		p := b.project(b.Budgets.Resolve(r.Project))
		estimate[p.Path] += percent
		original[r.Project] += percent
		local += percent
		if r.At > w.ReadingAt {
			sinceReading += percent
		}
		p.Windows[id].Tokens.Add(r.Tokens)
		if w.Spec.ID == b.primary {
			if p.ByModel[r.Model] == nil {
				p.ByModel[r.Model] = &Tokens{}
			}
			p.ByModel[r.Model].Add(r.Tokens)
		}
	}

	scale := w.scale(local, sinceReading)
	tracked = tracked && scale >= 0
	if tracked {
		plan := -1.0
		if w.Known {
			plan = w.Current
		}
		fresh := map[string]float64{}
		for project, cost := range original {
			fresh[project] = cost * scale
		}
		held := holdShares(before, w.Start, fresh, units, &w.Fit, b.Provider.Prices, scale, plan)
		if !held.equal(before) {
			merged := mergeShares(before, held, plan)
			if near(before.Start, held.Start) || before.Start <= held.Start {
				memory.Shares = merged
			}
			held = merged
		}
		estimate = map[string]float64{}
		for _, project := range sortedKeys(held.Projects) {
			estimate[b.Budgets.Resolve(project)] += held.Projects[project].Percent
		}
		scale = 1
	}

	w.Reserve = b.Budgets.reserve.effective(id, b.primary)
	if b.Budgets.reserve.follows(id, b.primary) {
		if w.available() {
			w.ReserveFollows = b.primary
		} else {
			w.Reserve = -1
		}
	}
	state := w.ReserveState()
	given := 0.0
	for _, path := range sortedKeys(b.projects) {
		p := b.projects[path]
		u := p.Windows[id]
		if scale >= 0 {
			u.Percent = estimate[path] * scale
		}
		if !p.ReserveUser && state != "none" {
			if state != "ok" {
				u.Reserve = state
			}
			u.ReserveRoom = max(0, 100-w.Reserve-w.Current)
		}
		given += max(0, u.Percent)
		shares, byDefault := b.Budgets.applied(path)
		u.BudgetDefault = byDefault
		u.Budget = shares.effective(id, b.primary)
		if shares.follows(id, b.primary) {
			if w.available() {
				u.BudgetFollows = b.primary
			} else {
				u.Budget = -1
			}
		}
	}
	if tracked && w.Fit.Calibrated {
		w.Local = given
		w.Elsewhere = max(0, w.Current-w.Local)
	}
	return forget
}

// read fills in the plan's side of a window from its credible readings.
func (w *WindowState) read(readings []Reading, now int64) {
	w.Start = now - w.Spec.Length
	if len(readings) == 0 {
		return
	}
	newest := readings[0]
	for _, r := range readings {
		if r.At >= newest.At {
			newest = r
		}
	}
	w.lastSeen = newest.At
	// The level is the highest of the window, from when it was first reached: a
	// session can repeat an older, lower one.
	last := newest
	for _, r := range readings {
		if near(r.ResetsAt, last.ResetsAt) &&
			(r.Percent > last.Percent+1e-9 || (abs(r.Percent-last.Percent) < 1e-9 && r.At < last.At)) {
			last = r
		}
	}
	// It holds until the latest reading that agrees with it. What was used up
	// to then is already in it.
	confirmed := last.At
	for _, r := range readings {
		if near(r.ResetsAt, last.ResetsAt) && r.Percent >= last.Percent-1 {
			confirmed = max(confirmed, r.At)
		}
	}
	w.ResetsAt = w.Spec.NextReset(last.ResetsAt, now)
	switch {
	case last.ResetsAt > 0 && (w.ResetsAt == 0 || now >= last.ResetsAt+w.Spec.Length):
		// The window is over, and nothing has read the next one.
		w.ResetsAt = 0
		if w.Spec.OnUse {
			w.Start = last.ResetsAt
		}
		return
	case last.ResetsAt > 0 && now >= last.ResetsAt:
		// It was reset on schedule since the last reading.
		w.Start, w.Reading, w.ReadingAt = last.ResetsAt, 0, last.ResetsAt
	default:
		w.Reading, w.ReadingAt = last.Percent, confirmed
		if last.ResetsAt > 0 {
			w.Start = last.ResetsAt - w.Spec.Length
		}
	}
	w.Known = true
}

func abs(v float64) float64 { return max(v, -v) }

// startOfUse is when the window that runs now began: with the first response
// after the one before it ended. It is after now when none runs.
func (b *builder) startOfUse(w *WindowState) int64 {
	start, end := w.Start, int64(0)
	first := sort.Search(len(b.Rows), func(i int) bool { return b.Rows[i].At >= w.Start })
	for _, r := range b.Rows[first:] {
		if r.At > b.Now {
			break
		}
		if w.Spec.Counts(r.Family) && (end == 0 || r.At >= end) {
			start, end = r.At, r.At+w.Spec.Length
		}
	}
	if end == 0 || end <= b.Now {
		return b.Now + 1
	}
	return start
}

// scale sets the window's totals and returns what the estimates are scaled by,
// or -1 when nothing was read and only tokens are known.
func (w *WindowState) scale(local, sinceReading float64) float64 {
	switch {
	case w.Fit.Calibrated:
		w.Current = local
		if w.Known {
			w.Current = w.Reading + sinceReading
		}
		scale := 1.0
		if local > w.Current && local > 0 {
			scale = w.Current / local
		}
		w.Local = local * scale
		w.Elsewhere = max(0, w.Current-w.Local)
		return scale
	case w.Known:
		// Everything on the plan is split among the projects by price.
		w.Current = w.Reading
		w.Local = w.Current
		if local > 0 {
			return w.Current / local
		}
		return 0
	}
	return -1
}

// TokenReport is the report of a token provider's account: totals only.
func TokenReport(account string, now int64, projects []*ProjectUsage) *Report {
	slices.SortFunc(projects, func(a, b *ProjectUsage) int { return cmp.Compare(a.Path, b.Path) })
	return &Report{Now: now, Provider: TokenProvider, Account: account, Projects: projects}
}

// Clone copies m deep enough for BuildReport to change the copy.
func (m WindowMemory) Clone() *WindowMemory {
	m.Shares.Projects = maps.Clone(m.Shares.Projects)
	return &m
}
