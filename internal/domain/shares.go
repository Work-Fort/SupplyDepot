// SPDX-License-Identifier: Apache-2.0

package domain

import (
	"maps"
	"reflect"
)

// Share is what a project was given of a window, and the cost units by model
// family that it was worked out from.
type Share struct {
	Percent float64            `json:"percent"`
	Counted map[string]float64 `json:"counted"`
}

// HeldShares are the shares of one run of a window. A window's tokens only
// grow, so a share does too: later reports keep it and add what came after.
type HeldShares struct {
	Start    int64            `json:"start"`
	Projects map[string]Share `json:"projects"` // as they are before any merge
}

func (h HeldShares) equal(o HeldShares) bool {
	return h.Start == o.Start && len(h.Projects) == len(o.Projects) &&
		(len(h.Projects) == 0 || reflect.DeepEqual(h.Projects, o.Projects))
}

// WindowKey names one window of an account.
type WindowKey struct{ Provider, Account, Window string }

// WindowMemory is what a report remembers of a window between calls.
type WindowMemory struct {
	Fit    Fit        `json:"fit"`
	FitAt  int64      `json:"fitAt"` // 0 when there is no fit
	Shares HeldShares `json:"shares"`
}

// holdShares works out the shares of a window that started at start. fresh is
// each project's share by itself, units what it was worked out from, and plan
// the plan's percentage (-1 when not known), which the shares never exceed
// unless they already did.
func holdShares(before HeldShares, start int64, fresh map[string]float64, units map[string]map[string]float64,
	fit *Fit, prices Prices, scale, plan float64) HeldShares {
	out := HeldShares{Start: start, Projects: map[string]Share{}}
	if near(before.Start, start) {
		out.Start = before.Start
		maps.Copy(out.Projects, before.Projects)
	}
	retained := len(out.Projects) > 0
	keys := map[string]bool{}
	for project := range out.Projects {
		keys[project] = true
	}
	for project := range fresh {
		keys[project] = true
	}
	order := sortedKeys(keys)

	base, added := map[string]float64{}, map[string]float64{}
	held, adding := 0.0, 0.0
	for _, project := range order {
		share, ok := out.Projects[project]
		if !ok {
			added[project] = fresh[project]
			adding += added[project]
			continue
		}
		base[project] = share.Percent
		held += share.Percent
		for _, family := range sortedKeys(units[project]) {
			if more := units[project][family] - share.Counted[family]; more > 0 {
				added[project] += fit.percentFor(family, more, prices) * scale
			}
		}
		adding += added[project]
	}
	// New usage only takes what the plan's percentage leaves.
	factor := 1.0
	if plan >= 0 && adding > 0 && retained {
		factor = min(1, max(0, plan-held)/adding)
	}
	// A held share can be below what the project used, when earlier reports
	// had less to go by. It is lifted with whatever is left after that.
	lift := map[string]float64{}
	if plan >= 0 {
		lifting, total := 0.0, 0.0
		for _, project := range order {
			have := base[project] + added[project]*factor
			total += have
			if gap := fresh[project] - have; gap > 1e-9 {
				lift[project] = gap
				lifting += gap
			}
		}
		take := 0.0
		if lifting > 0 {
			take = min(1, max(0, plan-total)/lifting)
		}
		for project := range lift {
			lift[project] *= take
		}
	}
	for _, project := range order {
		share := Share{Percent: base[project] + added[project]*factor + lift[project], Counted: map[string]float64{}}
		maps.Copy(share.Counted, out.Projects[project].Counted)
		for family, counted := range units[project] {
			share.Counted[family] = max(share.Counted[family], counted)
		}
		out.Projects[project] = share
	}
	return out
}

// mergeShares is what is kept of incoming shares over the stored ones: their
// growth is cut back to the room that the plan's percentage leaves.
func mergeShares(stored, incoming HeldShares, plan float64) HeldShares {
	if !near(stored.Start, incoming.Start) {
		if stored.Start > incoming.Start {
			return incoming // of an earlier window: reported, though not kept
		}
		stored = HeldShares{Start: incoming.Start}
	}
	held, growth := 0.0, 0.0
	for _, project := range sortedKeys(stored.Projects) {
		held += stored.Projects[project].Percent
	}
	for _, project := range sortedKeys(incoming.Projects) {
		growth += max(0, incoming.Projects[project].Percent-stored.Projects[project].Percent)
	}
	factor := 1.0
	if plan >= 0 && growth > 0 {
		factor = min(1, max(0, plan-held)/growth)
	}
	out := HeldShares{Start: stored.Start, Projects: make(map[string]Share, len(incoming.Projects))}
	for project, share := range incoming.Projects {
		have := stored.Projects[project].Percent
		share.Percent = have + max(0, share.Percent-have)*factor
		out.Projects[project] = share
	}
	return out
}
