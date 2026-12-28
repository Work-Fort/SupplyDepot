// SPDX-License-Identifier: Apache-2.0

package domain

import (
	"cmp"
	"math"
	"slices"
)

// The strategies that order the candidates that may start.
const (
	StrategyDrain      = "drain_soonest_reset" // the longest window that resets first
	StrategySequential = "sequential"          // the caller's own order
	StrategyBalance    = "balance"             // the most left
)

// The tiers of a candidate. Overflow is unmetered, for when no plan may start.
const (
	TierSubscription = "subscription"
	TierOverflow     = "overflow"
)

// A window this long or shorter is a burst window. Once it is nearly spent,
// work goes to an account that has some left of its own.
const (
	burstLength      = 6 * Hour
	spilloverPercent = 80
)

// Candidate is an account that a dispatcher could start work on.
type Candidate struct{ ID, Provider, Account, Group, Tier string }

// SelectWindow is one window that a candidate's work counts in.
type SelectWindow struct {
	Window   string
	Percent  float64
	ResetsAt int64
	Active   bool
	length   int64
	onUse    bool
	read     bool
}

// Ranked is a candidate as the service sees it.
type Ranked struct {
	Candidate Candidate
	Known     bool // there is a report of the account
	Decision  Decision
	Windows   []SelectWindow
	Longest   string   // the longest window's ID
	Headroom  *float64 // percent left; nil when not known
	ResetsAt  int64    // of the windows that hold it, else of the longest one
	ColdStart bool     // the longest window hasn't started
	Spillover bool     // a burst window is nearly spent, or holds it
	order     int
}

// RankOverflow is an unmetered candidate, which may always start.
func RankOverflow(c Candidate, order int, p Priority) Ranked {
	return Ranked{Candidate: c, order: order, Decision: Decision{Priority: p, Allow: true, Fresh: true}}
}

// RankUnknown is a candidate nothing is known of. It may start, as stale.
func RankUnknown(c Candidate, order int, p Priority) Ranked {
	return Ranked{Candidate: c, order: order, Decision: Decision{Priority: p, Allow: true}}
}

// RankKnown is a candidate that was decided on. report is nil for the token
// provider, and pool when nothing has read the account.
func RankKnown(c Candidate, order int, d Decision, report *Report, pool *Pool) Ranked {
	s := Ranked{Candidate: c, order: order, Known: true, Decision: d}
	if report != nil {
		s.Windows = report.candidateWindows(c.Group, pool)
	}
	longest := -1
	anyRead, used := false, 0.0
	for i, w := range s.Windows {
		if longest < 0 || w.length > s.Windows[longest].length {
			longest = i
		}
		anyRead = anyRead || w.read
		used = max(used, w.Percent)
		if w.length > 0 && w.length <= burstLength &&
			(w.Percent >= spilloverPercent || slices.Contains(d.Windows, w.Window)) {
			s.Spillover = d.Fresh
		}
	}
	if longest >= 0 {
		w := s.Windows[longest]
		s.Longest, s.ColdStart, s.ResetsAt = w.Window, w.onUse && !w.Active, w.ResetsAt
		if d.Fresh || anyRead {
			left := clampPercent(100 - used)
			s.Headroom = &left
		}
	}
	if d.Limited != nil && *d.Limited {
		s.Headroom = new(float64)
	}
	if !d.Allow {
		s.ResetsAt = d.ResetsAt
	}
	return s
}

func (r *Report) candidateWindows(group string, pool *Pool) []SelectWindow {
	var windows []SelectWindow
	for _, state := range r.dispatchWindows(group) {
		w := SelectWindow{Window: state.Spec.ID, length: state.Spec.Length, onUse: state.Spec.OnUse}
		if pool != nil {
			for _, read := range pool.Windows {
				if read.Window == w.Window {
					w.read, w.Percent = true, read.Percent
					w.ResetsAt = state.Spec.NextReset(read.ResetsAt, r.Now)
				}
			}
		}
		w.Active = !w.onUse || w.ResetsAt > 0 || w.Percent > 0
		windows = append(windows, w)
	}
	return windows
}

// Where a candidate falls, best first.
const (
	bucketFresh = iota
	bucketStale
	bucketOverflow
	bucketHeld
)

type rankKey struct {
	bucket          int
	spillover, cold int
	reset           int64
	fewerLeft       float64
	order           int
}

func (s *Ranked) key(strategy string, avoidColdStart bool) rankKey {
	reset := s.ResetsAt
	if reset <= 0 {
		reset = math.MaxInt64
	}
	k := rankKey{order: s.order}
	switch {
	case !s.Decision.Allow:
		k.bucket, k.reset = bucketHeld, reset
		return k
	case s.Candidate.Tier == TierOverflow:
		k.bucket = bucketOverflow
		return k
	case !s.Known || !s.Decision.Fresh:
		k.bucket = bucketStale
		return k
	}
	if s.Spillover {
		k.spillover = 1
	}
	if avoidColdStart && s.ColdStart {
		k.cold = 1
	}
	if strategy != StrategySequential && s.Headroom != nil {
		k.fewerLeft = -*s.Headroom
	}
	if strategy == StrategyDrain {
		k.reset = reset
	}
	return k
}

// Rank sorts candidates, best first.
func Rank(candidates []Ranked, strategy string, avoidColdStart bool) {
	slices.SortStableFunc(candidates, func(a, b Ranked) int {
		x, y := a.key(strategy, avoidColdStart), b.key(strategy, avoidColdStart)
		return cmp.Or(cmp.Compare(x.bucket, y.bucket), cmp.Compare(x.spillover, y.spillover),
			cmp.Compare(x.cold, y.cold), cmp.Compare(x.reset, y.reset),
			cmp.Compare(x.fewerLeft, y.fewerLeft), cmp.Compare(x.order, y.order))
	})
}

// Selection is the choice over ranked candidates.
type Selection struct {
	Allow, Fresh bool
	Verdict      Verdict // when none may start, the worst
	ResetsAt     int64   // when none may start, the first reset that would let one
}

// Choose sums up ranked candidates, of which there is at least one.
func Choose(ranked []Ranked) Selection {
	first := ranked[0].Decision
	s := Selection{Allow: first.Allow, Verdict: first.Verdict, Fresh: first.Fresh}
	if s.Allow {
		return s
	}
	for _, r := range ranked {
		s.Verdict = max(s.Verdict, r.Decision.Verdict)
		if r.ResetsAt > 0 && (s.ResetsAt == 0 || r.ResetsAt < s.ResetsAt) {
			s.ResetsAt = r.ResetsAt
		}
	}
	return s
}
