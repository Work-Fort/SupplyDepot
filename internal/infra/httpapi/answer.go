// SPDX-License-Identifier: Apache-2.0

package httpapi

import (
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Work-Fort/SupplyDepot/internal/app"
	"github.com/Work-Fort/SupplyDepot/internal/domain"
)

// The answers of the allot-hub routes. They are written by hand, not from the
// generated messages: those routes answer with 64-bit numbers as numbers, with
// null for what isn't known, and with keys that the data names.

type fields = map[string]any

func timeOrNull(ms int64) any {
	if ms > 0 {
		return ms
	}
	return nil
}

func textOrNull(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// percentOrNull rounds a percentage to hundredths. One below 0 isn't known.
func percentOrNull(v float64) any {
	if v < 0 {
		return nil
	}
	return math.Round(v*100) / 100
}

func iso(ms int64) string {
	if ms <= 0 {
		return ""
	}
	return time.UnixMilli(ms).UTC().Format("2006-01-02T15:04:05Z")
}

func poolAnswer(p *domain.Pool, now int64) fields {
	windows := make([]fields, len(p.Windows))
	for i, w := range p.Windows {
		var percent, remaining any
		if w.PercentKnown() {
			percent, remaining = w.Percent, w.Remaining
		}
		windows[i] = fields{"window": w.Window, "percent": percent, "resetsAt": timeOrNull(w.ResetsAt), "at": w.At,
			"label": w.Label, "shortLabel": w.ShortLabel, "primary": w.Primary, "remaining": remaining,
			"lengthSeconds": w.LengthSeconds, "active": w.Active, "startedAt": w.StartedAt, "pacePercent": w.PacePercent,
			"paceDelta": w.PaceDelta, "paceStatus": w.Pace, "tokens": w.Tokens, "estimated": w.Estimated}
	}
	var headroom any
	if p.HeadroomKnown() {
		headroom = p.Headroom
	}
	return fields{"id": p.ID, "provider": p.Provider, "account": p.Account, "headroom": headroom, "tightest": p.Tightest,
		"updatedAt": p.UpdatedAt, "fresh": p.Fresh, "stale": !p.Fresh, "ageSeconds": (now - p.UpdatedAt) / 1000,
		"limited": p.Limited, "limitedAt": timeOrNull(p.LimitedAt), "retryAt": timeOrNull(p.RetryAt), "windows": windows}
}

func poolsAnswer(a *app.PoolsAnswer) fields {
	pools := make([]fields, len(a.Pools))
	for i := range a.Pools {
		pools[i] = poolAnswer(&a.Pools[i], a.At)
	}
	return fields{"at": a.At, "freshForSeconds": a.FreshFor / 1000, "recommended": textOrNull(a.Recommended), "pools": pools}
}

func tokensAnswer(t domain.Tokens) fields {
	return fields{"input": t.Input, "output": t.Output, "cacheWrite5m": t.CacheWrite5m, "cacheWrite1h": t.CacheWrite1h,
		"cacheRead": t.CacheRead, "total": t.Total()}
}

func usageAnswer(u *domain.WindowUsage) fields {
	var source, kind any
	if u.Budget >= 0 {
		source, kind = "explicit", "own"
		if u.BudgetFollows != "" {
			source = "follows"
		}
		if u.BudgetDefault {
			kind = "default"
		}
	}
	return fields{"percent": percentOrNull(u.Percent), "budget": percentOrNull(u.Budget), "budgetSource": source,
		"budgetFollows": textOrNull(u.BudgetFollows), "budgetKind": kind, "reserve": textOrNull(u.Reserve),
		"reserveRoom": percentOrNull(u.ReserveRoom), "state": u.State(), "tokens": tokensAnswer(u.Tokens)}
}

func projectAnswer(r *domain.Report, p *domain.ProjectUsage) fields {
	models := fields{}
	for model, t := range p.ByModel {
		models[model] = tokensAnswer(*t)
	}
	windows := fields{}
	for id, u := range p.Windows {
		windows[id] = usageAnswer(u)
	}
	o := fields{"path": p.Path, "name": p.Name, "renamed": p.Renamed, "reserveUser": p.ReserveUser,
		"merged": append([]string{}, p.Merged...), "state": p.State(), "lastActive": iso(p.LastActive),
		"byModel": models, "allTime": tokensAnswer(p.Total), "windowUsage": windows}
	if len(r.Windows) > 0 {
		o[r.Primary+"ByModel"] = models
	}
	for id, u := range windows {
		o[id] = u
	}
	return o
}

func windowAnswer(w *domain.WindowState) fields {
	return fields{"known": w.Known, "shown": w.Shown(), "percent": percentOrNull(w.Current),
		"lastReading": percentOrNull(w.Reading), "lastReadingAt": iso(w.ReadingAt), "start": iso(w.Start),
		"resetsAt": iso(w.ResetsAt), "local": percentOrNull(w.Local), "elsewhere": percentOrNull(w.Elsewhere),
		"reserve": percentOrNull(w.Reserve), "reserveFollows": textOrNull(w.ReserveFollows), "reserveState": w.ReserveState(),
		"calibration": fields{"calibrated": w.Fit.Calibrated, "steps": w.Fit.Intervals, "stepsFromElsewhere": w.Fit.Outliers,
			"error": math.Round(w.Fit.RMSE*100) / 100}}
}

// statusAnswer has each window twice: under its own key, which allot's older
// clients read, and in the "windowReports" and "windowUsage" maps, which a
// schema can describe.
func statusAnswer(a *app.StatusAnswer) fields {
	r := a.Report
	reports, windows := fields{}, []fields{}
	for _, w := range r.Windows {
		reports[w.Spec.ID] = windowAnswer(w)
		windows = append(windows, fields{"id": w.Spec.ID, "label": w.Spec.Label, "shortLabel": w.Spec.ShortLabel,
			"budgetName": w.Spec.BudgetName, "primary": w.Spec.Primary, "listed": w.Spec.Primary || w.Shown()})
	}
	projects := make([]fields, len(r.Projects))
	for i, p := range r.Projects {
		projects[i] = projectAnswer(r, p)
	}
	machines := []fields{}
	for name, at := range a.Machines {
		machines = append(machines, fields{"name": name, "lastPush": time.UnixMilli(at).UTC().Format("2006-01-02T15:04:05Z")})
	}
	slices.SortFunc(machines, func(x, y fields) int { return strings.Compare(x["name"].(string), y["name"].(string)) })
	o := fields{"provider": r.Provider, "windows": windows, "windowReports": reports, "generatedAt": iso(r.Now),
		"account":  fields{"id": r.Account, "label": r.Account, "plan": "", "primary": false},
		"projects": projects, "machines": machines}
	for id, w := range reports {
		o[id] = w
	}
	if a.Pool != nil {
		o["pool"] = poolAnswer(a.Pool, r.Now)
	}
	return o
}

// decisionReason says in words why work may start or not.
func decisionReason(d domain.Decision) string {
	in, priority := strings.Join(d.Windows, ", "), d.Priority.String()+" priority"
	if d.Limited != nil {
		if *d.Limited {
			return "the account hit its limit; " + priority + " waits"
		}
		return "the plan reports only its limits, and none is hit; " + priority + " may start"
	}
	if len(d.Exhausted) > 0 {
		return "nothing is left in " + strings.Join(d.Exhausted, ", ") + "; " + priority + " waits"
	}
	reason := "within budget"
	switch d.Verdict {
	case domain.VerdictOK:
	case domain.VerdictNear:
		reason = "near budget or the plan's reserve in " + in
	case domain.VerdictOver:
		reason = "over budget in " + in
	case domain.VerdictReserve:
		reason = "the plan's reserve is reached in " + in
	}
	switch {
	case !d.Fresh:
		return reason + "; readings are stale, so " + priority + " may start (fail-open)"
	case d.Allow:
		return reason + "; " + priority + " may start"
	}
	return reason + "; " + priority + " waits"
}

func budgetAnswer(q app.BudgetQuestion, d domain.Decision) fields {
	var resetsAt any
	if d.Verdict != domain.VerdictOK {
		resetsAt = timeOrNull(d.ResetsAt)
	}
	return fields{"provider": q.Provider, "account": q.Account, "project": q.Project, "priority": d.Priority.String(),
		"verdict": d.Verdict.String(), "allow": d.Allow, "fresh": d.Fresh, "stale": !d.Fresh, "resetsAt": resetsAt,
		"reason": decisionReason(d)}
}

func candidateAnswer(c domain.Candidate) fields {
	return fields{"id": c.ID, "provider": c.Provider, "account": c.Account, "group": c.Group, "tier": c.Tier}
}

func candidateReason(s *domain.Ranked) string {
	if s.Candidate.Tier == domain.TierOverflow {
		return "overflow: unmetered, for when no subscription may start"
	}
	if !s.Known {
		return "the hub has no report of this account; it may start (fail-open)"
	}
	reason := decisionReason(s.Decision)
	if s.Spillover {
		reason += "; a short window is nearly spent"
	}
	if s.ColdStart {
		reason += "; its " + s.Longest + " window hasn't started"
	}
	return reason
}

func strategyReason(s *domain.Ranked, strategy string) string {
	why := "the most headroom"
	switch {
	case strategy == domain.StrategySequential:
		why = "the first in order that may start"
	case strategy == domain.StrategyDrain && s.ResetsAt > 0:
		why = s.Longest + " resets soonest"
	case strategy == domain.StrategyDrain:
		why = "none that may start has a reset known"
	}
	if s.Headroom != nil {
		why += " (" + strconv.FormatFloat(*s.Headroom, 'g', 4, 64) + "% left)"
	}
	if s.ColdStart {
		why += "; its " + s.Longest + " window starts with this work"
	}
	if s.Spillover {
		why += "; every fresh candidate's short window is nearly spent"
	}
	return strategy + ": " + why
}

func selectionReason(q app.SelectQuestion, a *app.SelectAnswer) string {
	first := &a.Ranked[0]
	switch {
	case !a.Selection.Allow:
		return "no candidate may start; the first to: " + first.Candidate.ID + ": " + candidateReason(first)
	case first.Candidate.Tier == domain.TierOverflow:
		return "no subscription may start; overflow takes the work"
	case !first.Known || !first.Decision.Fresh:
		return "no candidate with fresh readings may start; " + candidateReason(first)
	}
	return strategyReason(first, q.Strategy)
}

func selectAnswer(q app.SelectQuestion, a *app.SelectAnswer) fields {
	ranked := make([]fields, len(a.Ranked))
	for i := range a.Ranked {
		s := &a.Ranked[i]
		windows := make([]fields, len(s.Windows))
		for j, w := range s.Windows {
			windows[j] = fields{"window": w.Window, "percent": w.Percent, "resetsAt": timeOrNull(w.ResetsAt), "active": w.Active}
		}
		o := candidateAnswer(s.Candidate)
		o["allow"], o["verdict"] = s.Decision.Allow, s.Decision.Verdict.String()
		o["fresh"], o["stale"] = s.Decision.Fresh, !s.Decision.Fresh
		o["headroom"], o["resetsAt"], o["windows"], o["reason"] = s.Headroom, timeOrNull(s.ResetsAt), windows, candidateReason(s)
		ranked[i] = o
	}
	var selected any
	if a.Selection.Allow {
		selected = candidateAnswer(a.Ranked[0].Candidate)
	}
	return fields{"allow": a.Selection.Allow, "selected": selected, "verdict": a.Selection.Verdict.String(),
		"fresh": a.Selection.Fresh, "stale": !a.Selection.Fresh, "resetsAt": timeOrNull(a.Selection.ResetsAt),
		"reason": selectionReason(q, a), "ranked": ranked}
}
