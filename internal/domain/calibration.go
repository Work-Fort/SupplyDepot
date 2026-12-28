// SPDX-License-Identifier: Apache-2.0

package domain

import (
	"cmp"
	"math"
	"slices"
)

// Fit is how many percentage points of a window one cost unit of each model
// family uses.
type Fit struct {
	Window     string             `json:"window"`
	PerUnit    map[string]float64 `json:"perUnit"`
	Intervals  int                `json:"intervals"` // steps the fit used
	Outliers   int                `json:"outliers"`  // steps dropped as usage from elsewhere
	RMSE       float64            `json:"rmse"`
	Calibrated bool               `json:"calibrated"` // else PerUnit holds the price ratios
}

func (f *Fit) percentFor(family string, units float64, prices Prices) float64 {
	if rate, ok := f.PerUnit[family]; ok {
		return rate * units
	}
	// A family the fit hasn't seen is scaled by price from the ones it has.
	ratio := 0.0
	for _, seen := range sortedKeys(f.PerUnit) {
		ratio += f.PerUnit[seen] / prices.Of(seen)
	}
	if len(f.PerUnit) > 0 {
		ratio /= float64(len(f.PerUnit))
	}
	return ratio * prices.Of(family) * units
}

// movedMaterially reports whether a refit moved a rate by a factor of two.
// Rates drift by less within a window, so the earlier fit was wrong.
func (f *Fit) movedMaterially(after *Fit) bool {
	if !f.Calibrated || !after.Calibrated {
		return false
	}
	for family, rate := range after.PerUnit {
		if before := f.PerUnit[family]; before > 0 && rate > 0 && (rate/before >= 2 || rate/before <= 0.5) {
			return true
		}
	}
	return false
}

const (
	// Sources disagree about a reset by up to this much.
	resetSkew = 2 * Hour
	// A session's status line can be a point or two behind the plan.
	contradictionGap  = 3
	contradictionSpan = Hour / 2
	contradictors     = 3
	// A fit replaces the price ratios from this many steps on.
	minimumIntervals = 6
	chainsPerReading = 8
)

func near(a, b int64) bool { return a-b <= resetSkew && b-a <= resetSkew }

// predatesWindow reports whether r is dated before the window it names began.
func (r *Reading) predatesWindow(length int64) bool {
	return r.Source != SourceLimit && r.ResetsAt > 0 && r.At+resetSkew < r.ResetsAt-length
}

// contradicted reports whether the readings that follow sorted[at] show that it
// was wrong: three others soon after, all far below it, or one of the plan's
// own record (no session) against a session's.
func contradicted(sorted []Reading, at int) bool {
	r := &sorted[at]
	if r.Source == SourceLimit {
		return false
	}
	below, record := 0, 0
	for i := at + 1; i < len(sorted) && sorted[i].At-r.At <= contradictionSpan; i++ {
		other := &sorted[i]
		if (r.Session == other.Session && r.Source == other.Source) || !near(other.ResetsAt, r.ResetsAt) {
			continue
		}
		if other.Percent > r.Percent-contradictionGap {
			return false
		}
		below++
		if other.Session == "" {
			record++
		}
	}
	return below >= contradictors || (record > 0 && r.Session != "")
}

// chain is one way to end a rising run of readings.
type chain struct {
	count, plan     int     // its readings, and how many are the plan's own record
	top             float64 // the highest level in it
	prev, prevState int     // where it came from; prev is its own index at the start
}

func (c chain) compare(o chain) int {
	return cmp.Or(cmp.Compare(c.count, o.count), cmp.Compare(c.plan, o.plan))
}

// longestRise marks the longest chain of readings that rises.
func longestRise(run []Reading) []bool {
	in := make([]bool, len(run))
	stored := make([][]chain, len(run))
	last, lastState := 0, 0
	var chains []chain
	// add keeps the best chain of each top, the first of equals.
	add := func(c chain) {
		for i := range chains {
			if chains[i].top == c.top {
				if c.compare(chains[i]) > 0 {
					chains[i] = c
				}
				return
			}
		}
		chains = append(chains, c)
	}
	for j := range run {
		r := &run[j]
		own, gap := 0, float64(contradictionGap)
		if r.Session == "" {
			own, gap = 1, 0 // the plan's own record is never behind
		}
		chains = append(chains[:0], chain{1, own, r.Percent, j, 0})
		for from := range j {
			for state, c := range stored[from] {
				if r.Percent >= c.top-gap {
					add(chain{c.count + 1, c.plan + own, max(c.top, r.Percent), from, state})
				}
			}
		}
		// Only the chains that no other beats on both length and top stay.
		slices.SortFunc(chains, func(a, b chain) int { return cmp.Compare(a.top, b.top) })
		kept := chains[:0]
		for _, c := range chains {
			if len(kept) == 0 || c.compare(kept[len(kept)-1]) > 0 {
				kept = append(kept, c)
			}
		}
		kept = kept[max(0, len(kept)-chainsPerReading):]
		stored[j] = slices.Clone(kept)
		for k, c := range stored[j] {
			if stored[last][lastState].compare(c) <= 0 {
				last, lastState = j, k
			}
		}
	}
	for at, state := last, lastState; len(run) > 0; {
		in[at] = true
		c := stored[at][state]
		if c.prev == at {
			break
		}
		at, state = c.prev, c.prevState
	}
	return in
}

// outranked reports whether the plan's own record disagrees with the session's
// reading at k: it was higher before, or lower after.
func outranked(run []Reading, k int) bool {
	if run[k].Session == "" {
		return false
	}
	for j := range run {
		if run[j].Session != "" {
			continue
		}
		if (j < k && run[k].Percent < run[j].Percent-contradictionGap) || (j >= k && run[k].Percent > run[j].Percent) {
			return true
		}
	}
	return false
}

// keepsOfRun marks the readings of a run that can be true together.
func keepsOfRun(run []Reading) []bool {
	keep := make([]bool, len(run))
	var standing []Reading
	var at []int
	for k := range run {
		if !outranked(run, k) {
			standing = append(standing, run[k])
			at = append(at, k)
		}
	}
	top := -1.0
	for i, in := range longestRise(standing) {
		r := &standing[i]
		if in {
			keep[at[i]] = true
			top = max(top, r.Percent)
		} else if top >= 0 && r.Session != "" && r.Percent <= top && r.Percent >= top-contradictionGap {
			keep[at[i]] = true // stale rather than wrong
		}
	}
	return keep
}

// keepRising drops the readings that can't be true, since use never falls
// within a window.
func keepRising(sorted []Reading) []Reading {
	var resets []int64
	var windows [][]int
	for i, r := range sorted {
		if r.Source == SourceLimit || r.ResetsAt <= 0 {
			continue
		}
		w := slices.IndexFunc(resets, func(reset int64) bool { return near(reset, r.ResetsAt) })
		if w < 0 {
			w = len(resets)
			resets, windows = append(resets, r.ResetsAt), append(windows, nil)
		}
		windows[w] = append(windows[w], i)
	}
	drop := make([]bool, len(sorted))
	for _, members := range windows {
		run := make([]Reading, 0, len(members))
		start, level := 0, -1.0
		flush := func(end int) {
			for k, keep := range keepsOfRun(run) {
				drop[members[start+k]] = !keep
			}
			run, start = run[:0], end
		}
		for k, i := range members {
			r := sorted[i]
			if r.Session == "" {
				// The plan's own record fell: the plan was reset early, and what
				// came before stays true.
				if level >= 0 && r.Percent < level-contradictionGap {
					flush(k)
				}
				level = r.Percent
			}
			run = append(run, r)
		}
		flush(len(members))
	}
	kept := make([]Reading, 0, len(sorted))
	for i, r := range sorted {
		if !drop[i] {
			kept = append(kept, r)
		}
	}
	return kept
}

// Credible returns the readings that can be true of a window of this length, in
// time order.
func Credible(readings []Reading, length int64) []Reading {
	sorted := make([]Reading, 0, len(readings))
	for _, r := range readings {
		if r.Plausible() {
			sorted = append(sorted, r)
		}
	}
	record := func(r *Reading) int {
		if r.Session == "" {
			return 1
		}
		return 0
	}
	slices.SortStableFunc(sorted, func(a, b Reading) int {
		return cmp.Or(cmp.Compare(a.At, b.At), record(&a)-record(&b), cmp.Compare(a.Session, b.Session),
			cmp.Compare(a.Source, b.Source), cmp.Compare(a.Percent, b.Percent))
	})
	// Setting one reading aside can leave another contradicted.
	for {
		var own []int64 // the resets of windows with readings of their own
		for i := range sorted {
			if !sorted[i].predatesWindow(length) && !slices.Contains(own, sorted[i].ResetsAt) {
				own = append(own, sorted[i].ResetsAt)
			}
		}
		kept := make([]Reading, 0, len(sorted))
		for i := range sorted {
			foreign := sorted[i].predatesWindow(length) &&
				slices.ContainsFunc(own, func(reset int64) bool { return near(reset, sorted[i].ResetsAt) })
			if !foreign && !contradicted(sorted, i) {
				kept = append(kept, sorted[i])
			}
		}
		kept = keepRising(kept)
		if len(kept) == len(sorted) {
			return sorted
		}
		sorted = kept
	}
}

// step is a rise of the plan's percentage between two moments.
type step struct {
	from, to, resetsAt int64
	delta              float64
}

// stepsOf cuts credible readings into rises of at least a point.
func stepsOf(readings []Reading, length int64) []step {
	var out []step
	var resetsAt, anchorAt int64
	anchor, level := -1.0, -1.0
	for _, r := range readings {
		if anchor < 0 || !near(r.ResetsAt, resetsAt) {
			if anchor >= 0 && r.ResetsAt < resetsAt {
				continue // a late reading of a window that is over
			}
			// A window starts at 0%, so its first reading is a step from there.
			resetsAt, anchorAt, anchor, level = r.ResetsAt, r.ResetsAt-length, 0, 0
			if r.At < anchorAt || r.ResetsAt <= 0 {
				anchor, level, anchorAt = r.Percent, r.Percent, r.At
				continue
			}
		}
		if r.Percent <= level {
			continue
		}
		level = r.Percent
		if level-anchor >= 1 {
			out = append(out, step{anchorAt, r.At, resetsAt, level - anchor})
			anchor, anchorAt = level, r.At
		}
	}
	return out
}

// scaleOf is the least-squares scale of costs to deltas, weighted by one over
// the cost, and its root mean square error.
func scaleOf(costs, deltas []float64) (scale, rmse float64) {
	var ata, aty float64
	for i, cost := range costs {
		weight := 1.0
		if cost > 0 {
			weight = 1 / math.Sqrt(cost)
		}
		c, d := cost*weight, deltas[i]*weight
		ata += c * c
		aty += c * d
	}
	if ata > 0 {
		scale = max(0, aty/ata)
	}
	for i, cost := range costs {
		rmse += (deltas[i] - cost*scale) * (deltas[i] - cost*scale)
	}
	if len(costs) > 0 {
		rmse = math.Sqrt(rmse / float64(len(costs)))
	}
	return scale, rmse
}

// newFit fits the latest window's rises to the cost of the responses behind
// them. readings are credible ones and rows are in time order.
func newFit(spec *WindowSpec, prices Prices, readings []Reading, rows []*UsageRow) Fit {
	fit := Fit{Window: spec.ID, PerUnit: map[string]float64{}}
	index := map[string]int{}
	var families []string
	for i := range rows {
		if f := rows[i].Family; spec.Counts(f) {
			if _, ok := index[f]; !ok {
				index[f] = 0
				families = append(families, f)
			}
		}
	}
	slices.Sort(families)
	for i, f := range families {
		index[f] = i
	}
	steps := stepsOf(readings, spec.Length)
	var latest int64
	for _, s := range steps {
		latest = max(latest, s.resetsAt)
	}
	var costs, deltas []float64
	// The running cost of each family up to the moments the steps begin and end.
	var moments []int64
	for _, s := range steps {
		moments = append(moments, s.from, s.to)
	}
	slices.Sort(moments)
	sums := make(map[int64][]float64, len(moments))
	running, next := make([]float64, len(families)), 0
	for _, moment := range moments {
		for ; next < len(rows) && rows[next].At <= moment; next++ {
			if i, ok := index[rows[next].Family]; ok {
				running[i] += rows[next].Units
			}
		}
		sums[moment] = slices.Clone(running)
	}
	for _, s := range steps {
		if !near(s.resetsAt, latest) {
			continue // the allotment changes between weeks
		}
		cost, to, from := 0.0, sums[s.to], sums[s.from]
		for i, f := range families {
			cost += prices.Of(f) * (to[i] - from[i])
		}
		if cost /= 1e6; cost > 0 {
			costs, deltas = append(costs, cost), append(deltas, s.delta)
		}
	}
	scale, rmse := scaleOf(costs, deltas)
	// A step that rose far more than the usage explains was mostly someone else.
	var keptCosts, keptDeltas []float64
	for i, cost := range costs {
		if deltas[i]-cost*scale > max(0.5, 2.5*rmse) {
			fit.Outliers++
			continue
		}
		keptCosts, keptDeltas = append(keptCosts, cost), append(keptDeltas, deltas[i])
	}
	if fit.Outliers > 0 {
		scale, rmse = scaleOf(keptCosts, keptDeltas)
	}
	fit.RMSE, fit.Intervals = rmse, len(keptCosts)
	scale /= 1e6
	fit.Calibrated = fit.Intervals >= minimumIntervals && scale > 0
	for _, f := range families {
		fit.PerUnit[f] = prices.Of(f)
		if fit.Calibrated {
			fit.PerUnit[f] = scale * prices.Of(f)
		}
	}
	return fit
}
