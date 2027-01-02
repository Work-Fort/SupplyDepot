// SPDX-License-Identifier: Apache-2.0

package domain

import (
	"slices"
	"sort"
)

// Pace compares a window's use with the time gone in it.
type Pace string

// The values of Pace.
const (
	PaceIdle     Pace = "idle"
	PaceUnder    Pace = "under"
	PaceOn       Pace = "on"
	PaceOver     Pace = "over"
	PaceCritical Pace = "critical"
)

func paceOf(percent, delta float64) Pace {
	switch {
	case percent >= 100 || delta > 15:
		return PaceCritical
	case delta > 5:
		return PaceOver
	case delta >= -5:
		return PaceOn
	}
	return PaceUnder
}

// PoolWindow is one limit window of a pool. A nil field is not known.
type PoolWindow struct {
	Window, Label, ShortLabel string
	Primary, Active           bool
	Percent, Remaining        float64 // meaningful when PercentKnown
	ResetsAt, At              int64
	LengthSeconds, StartedAt  *int64
	PacePercent, PaceDelta    *float64
	Pace                      Pace
	// Tokens is set only on a plan that reports no percentages: what was used
	// in the rolling window that ends now.
	Tokens *int64
	// Estimated percentages are the tokens against a cap set by hand.
	Estimated bool
}

// PercentKnown reports whether Percent and Remaining mean anything.
func (w PoolWindow) PercentKnown() bool { return w.Tokens == nil || w.Estimated }

// exhausted reports whether nothing is left of a window of a length. A reading
// that doesn't say when the window resets counts for as long as one lasts.
func (w PoolWindow) exhausted(length, now int64) bool {
	return w.Percent >= 100 && (w.ResetsAt > now || w.ResetsAt <= 0 && now-w.At < length)
}

// Pool is one account of one provider's plan, over every machine.
type Pool struct {
	ID, Provider, Account string
	Windows               []PoolWindow // by window ID
	Tightest              string
	Headroom              float64 // meaningful when HeadroomKnown
	UpdatedAt             int64
	Fresh                 bool
	Metered               bool // there are readings of percentages
	Limited               bool
	LimitedAt, RetryAt    int64
	Estimated             bool
}

// HeadroomKnown reports whether Headroom means anything.
func (p Pool) HeadroomKnown() bool { return p.Metered || p.Limited || p.Estimated }

// The rolling windows of a plan that reports no percentages.
const (
	TokensShort = 5 * Hour
	TokensLong  = 7 * Day
)

// TokenUse is what an account used lately, all kinds of tokens together.
type TokenUse struct {
	Account         string
	InShort, InLong int64
	LastAt          int64
}

// TokenCap is what an account is taken to have in each rolling window; 0 is no cap.
type TokenCap struct{ InShort, InLong int64 }

// Aliases map an account as a machine names it to its name in the fleet.
type Aliases map[string]string

// Of is the fleet's name of an account.
func (a Aliases) Of(account string) string {
	if to := a[account]; to != "" {
		return to
	}
	return account
}

// Names are what machines may call an account.
func (a Aliases) Names(account string) []string {
	var names []string
	if a.Of(account) == account {
		names = append(names, account)
	}
	for name := range a {
		if name != account && a.Of(name) == account {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	if names == nil {
		return []string{account} // its own name stands for another account
	}
	return names
}

func clampPercent(v float64) float64 { return min(max(v, 0), 100) }

type windowKey struct{ provider, account, window string }

func poolWindow(window string, r Reading, spec *WindowSpec, now int64) PoolWindow {
	w := PoolWindow{Window: window, Label: window, ShortLabel: window, Active: r.ResetsAt > now,
		ResetsAt: r.ResetsAt, At: r.At, Pace: PaceIdle}
	if r.ResetsAt <= 0 || r.ResetsAt > now {
		w.Percent = clampPercent(r.Percent) // it hasn't reset since
	}
	w.Remaining = clampPercent(100 - w.Percent)
	if spec == nil {
		return w
	}
	w.Label, w.ShortLabel, w.Primary = spec.Label, spec.ShortLabel, spec.Primary
	seconds := spec.Length / 1000
	w.LengthSeconds = &seconds
	if w.Active {
		started := w.ResetsAt - spec.Length
		pace := clampPercent(float64(now-started) / float64(spec.Length) * 100)
		delta := w.Percent - pace
		w.StartedAt, w.PacePercent, w.PaceDelta, w.Pace = &started, &pace, &delta, paceOf(w.Percent, delta)
	}
	return w
}

// tighter reports whether window a limits its pool more than window b: the one
// with more used, then an active one, then a primary one.
func tighter(a, b PoolWindow) bool {
	switch {
	case a.Percent != b.Percent:
		return a.Percent > b.Percent
	case a.Active != b.Active:
		return a.Active
	case a.Primary != b.Primary:
		return a.Primary
	}
	return false
}

// resetSince reports whether every window has reset since it was read, so the
// pool is known to be unused though nothing has read it since.
func (p Pool) resetSince(now int64) bool {
	primary := false
	for _, w := range p.Windows {
		reset := w.ResetsAt > 0 && w.ResetsAt <= now
		idle := w.ResetsAt == 0 && w.Percent == 0
		if !reset && !idle {
			return false
		}
		primary = primary || (w.Primary && reset)
	}
	return primary
}

// AccountKey names an account of a provider.
type AccountKey struct{ Provider, Account string }

// MeteredInput is what is known of the accounts of plans that report
// percentages, by the names that machines give them.
type MeteredInput struct {
	Readings []Reading
	Limits   []Limit
	Answered map[AccountKey]int64 // when each account last answered
}

// meteredLimits are the limits that hold an account now, by its name in the
// fleet. Only an answer after the limit lifts it early. A reading doesn't: it
// can be older than it says.
func meteredLimits(in MeteredInput, aliases Aliases, now int64) map[AccountKey]Limit {
	limits := map[AccountKey]Limit{}
	for _, l := range in.Limits {
		if l.Provider == "" || l.Account == "" || l.At <= 0 {
			continue
		}
		key := AccountKey{l.Provider, aliases.Of(l.Account)}
		latest, ok := limits[key]
		if !ok || l.At > latest.At || (l.At == latest.At && outlasts(l, latest, Limit.meteredEnd)) {
			limits[key] = l
		}
	}
	answered := map[AccountKey]int64{}
	for key, at := range in.Answered {
		key.Account = aliases.Of(key.Account)
		answered[key] = max(answered[key], at)
	}
	for key, l := range limits {
		if answered[key] > l.At || now >= l.meteredEnd() {
			delete(limits, key)
		}
	}
	return limits
}

// MeteredPools returns the pools the readings show, and those of accounts that
// only a limit is known of while it holds them, by ID. A pool is fresh when its
// newest reading is at most freshFor old, or it has reset since, or a limit
// holds it.
func MeteredPools(in MeteredInput, aliases Aliases, now, freshFor int64, providers []Provider) []Pool {
	latest := map[windowKey]Reading{}
	for _, r := range in.Readings {
		if r.Account == "" || r.Provider == "" || r.Window == "" || !r.Plausible() {
			continue
		}
		key := windowKey{r.Provider, aliases.Of(r.Account), r.Window}
		// A level only rises, so of two at one moment the higher is the later.
		if old, ok := latest[key]; !ok || r.At > old.At || (r.At == old.At && r.Percent > old.Percent) {
			latest[key] = r
		}
	}
	keys := make([]windowKey, 0, len(latest))
	for key := range latest {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		a, b := keys[i], keys[j]
		if a.provider != b.provider {
			return a.provider < b.provider
		}
		if a.account != b.account {
			return a.account < b.account
		}
		return a.window < b.window
	})
	specs := map[string]*WindowSpec{}
	for _, p := range providers {
		for i := range p.Windows {
			specs[p.ID+"\x00"+p.Windows[i].ID] = &p.Windows[i]
		}
	}
	byID := map[string]*Pool{}
	var order []string
	for _, key := range keys {
		r := latest[key]
		id := key.provider + "-" + key.account
		pool := byID[id]
		if pool == nil {
			pool = &Pool{ID: id, Metered: true}
			byID[id] = pool
			order = append(order, id)
		}
		pool.Provider, pool.Account = key.provider, key.account
		pool.Windows = append(pool.Windows, poolWindow(key.window, r, specs[key.provider+"\x00"+key.window], now))
		pool.UpdatedAt = max(pool.UpdatedAt, r.At)
	}
	limits := meteredLimits(in, aliases, now)
	for key := range limits {
		if id := key.Provider + "-" + key.Account; byID[id] == nil {
			byID[id] = &Pool{ID: id, Provider: key.Provider, Account: key.Account}
			order = append(order, id)
		}
	}
	sort.Strings(order)
	pools := make([]Pool, 0, len(order))
	for _, id := range order {
		p := byID[id]
		if l, ok := limits[AccountKey{p.Provider, p.Account}]; ok {
			p.Limited, p.LimitedAt, p.RetryAt = true, l.At, l.meteredEnd()
		}
		if !p.Metered {
			p.UpdatedAt, p.Fresh = p.LimitedAt, true
			pools = append(pools, *p)
			continue
		}
		tightest := p.Windows[0]
		for _, w := range p.Windows[1:] {
			if tighter(w, tightest) {
				tightest = w
			}
		}
		p.Tightest = tightest.Window
		p.Headroom = clampPercent(100 - tightest.Percent)
		p.Fresh = now-p.UpdatedAt <= freshFor || p.resetSince(now)
		if p.Limited {
			p.Headroom, p.UpdatedAt, p.Fresh = 0, max(p.UpdatedAt, p.LimitedAt), true
		}
		pools = append(pools, *p)
	}
	return pools
}

// Deadline is when a limit ends as its sender said: when the plan resets, else
// when to retry. It is 0 when neither is after the limit.
func (l Limit) Deadline() int64 {
	switch {
	case l.ResetsAt > l.At:
		return l.ResetsAt
	case l.RetryAt > l.At:
		return l.RetryAt
	}
	return 0
}

// End is when a limit ends by itself: when the plan resets if the provider
// said so, else a short window after it was hit, or when to retry if later.
func (l Limit) End() int64 {
	if l.ResetsAt > l.At {
		return l.ResetsAt
	}
	return max(l.At+TokensShort, l.RetryAt)
}

// meteredEnd is End for a plan that reports percentages. Its short window isn't
// what every refusal is about, so a time to retry is taken at its word.
func (l Limit) meteredEnd() int64 {
	if end := l.Deadline(); end != 0 {
		return end
	}
	return l.End()
}

// TokenPools returns the pools of the token provider, by ID: one for each
// account with a response or a limit.
func TokenPools(provider string, uses []TokenUse, limits []Limit, caps map[string]TokenCap, aliases Aliases, now, freshFor int64) []Pool {
	type account struct {
		use   TokenUse
		limit Limit
	}
	accounts := map[string]*account{}
	of := func(name string) *account {
		name = aliases.Of(name)
		if accounts[name] == nil {
			accounts[name] = &account{}
		}
		return accounts[name]
	}
	for _, use := range uses {
		if use.Account == "" {
			continue
		}
		sum := &of(use.Account).use
		sum.InShort += use.InShort
		sum.InLong += use.InLong
		sum.LastAt = max(sum.LastAt, use.LastAt)
	}
	for _, l := range limits {
		if l.Provider != provider || l.Account == "" || l.At <= 0 {
			continue
		}
		latest := &of(l.Account).limit
		if l.At > latest.At || (l.At == latest.At && outlasts(l, *latest, Limit.End)) {
			*latest = l
		}
	}
	names := make([]string, 0, len(accounts))
	for name := range accounts {
		names = append(names, name)
	}
	sort.Strings(names)
	pools := make([]Pool, 0, len(names))
	for _, name := range names {
		a := accounts[name]
		tokens := func(label, short string, length, used, limit int64) PoolWindow {
			seconds := length / 1000
			w := PoolWindow{Window: provider + "." + short, Label: label, ShortLabel: short, At: now,
				Remaining: 100, LengthSeconds: &seconds, Tokens: &used, Pace: PaceIdle}
			if limit > 0 {
				w.Estimated = true
				w.Percent = min(float64(used)/float64(limit)*100, 100)
				w.Remaining = 100 - w.Percent
			}
			return w
		}
		p := Pool{ID: provider + "-" + name, Provider: provider, Account: name,
			UpdatedAt: max(a.use.LastAt, a.limit.At),
			Windows: []PoolWindow{
				tokens("Last 5 hours", "5h", TokensShort, a.use.InShort, caps[name].InShort),
				tokens("Last 7 days", "7d", TokensLong, a.use.InLong, caps[name].InLong),
			}}
		// A response after the limit means that it was lifted.
		p.Limited = a.limit.At > 0 && a.use.LastAt <= a.limit.At && now < a.limit.End()
		if p.Limited {
			p.LimitedAt, p.RetryAt = a.limit.At, a.limit.End()
		} else {
			for _, w := range p.Windows {
				if w.Estimated && (!p.Estimated || w.Remaining < p.Headroom) {
					p.Estimated, p.Tightest, p.Headroom = true, w.Window, w.Remaining
				}
			}
		}
		p.Fresh = p.Limited || now-p.UpdatedAt <= freshFor
		pools = append(pools, p)
	}
	return pools
}

// outlasts orders two limits of one moment: one that says when the plan resets
// wins, then the one with the later end.
func outlasts(a, b Limit, end func(Limit) int64) bool {
	if x, y := a.ResetsAt > a.At, b.ResetsAt > b.At; x != y {
		return x
	}
	return end(a) > end(b)
}

// Recommended is the ID of the fresh pool with the most headroom, or "". A
// pool that is limited or only estimated is never recommended.
func Recommended(pools []Pool) string {
	best := -1
	for i, p := range pools {
		if p.Fresh && p.Metered && !p.Limited && (best < 0 || p.Headroom > pools[best].Headroom) {
			best = i
		}
	}
	if best < 0 {
		return ""
	}
	return pools[best].ID
}
