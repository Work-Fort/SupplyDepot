// SPDX-License-Identifier: Apache-2.0

package app

import (
	"cmp"
	"context"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/Work-Fort/SupplyDepot/internal/domain"
)

// ledger keeps the recent usage in memory, so that a routing question reads
// neither the whole history nor the last month of it. It is loaded once, and
// before each question it reads what pushes changed since.
//
// It also works out whose each response was. A machine names the account of
// most of its responses; the others are of the account that the session last
// answered as, or else of the first one it did, if that existed by then.
type ledger struct {
	store domain.UsageStore

	mu        sync.RWMutex
	rev       int64 // -1 until loaded
	shares    map[string]int64
	providers map[string]*usage
	memory    map[domain.WindowKey]*domain.WindowMemory
	dirty     map[domain.WindowKey]bool
}

// usage is the ledger of one provider.
type usage struct {
	rows     []*row // oldest first
	bySeq    map[int64]*row
	sessions map[domain.SessionKey]*session
	readings map[string]*series // by window
	latest   map[[2]string][]domain.StoredReading
	resets   map[[2]string]domain.StoredReading
	first    map[string]int64 // when each account first answered in a session
	last     map[string]int64 // when each account last answered at all, failed turns aside
	schedule int              // moves on with resets
}

type row struct {
	domain.UsageRow
	seq     int64
	id      string
	account string // as the machine named it
	session *session
	owner
}

// owner is an account as its machine names it. A guess counts only from when
// the account first answered.
type owner struct {
	name  string
	guess bool
}

type session struct {
	key      domain.SessionKey
	rows     []*row // by time, then ID
	readings []*reading
}

type reading struct {
	domain.StoredReading
	owner
}

// series are the readings of one window, oldest first.
type series struct {
	readings []*reading
	version  int                 // moves on when any account's readings may have changed
	versions map[string]int      // the same for one account, as its machine names it
	matched  bool                // some go to the account whose schedule they match
	credible map[string]credible // by account
}

type credible struct {
	version, from int
	aliases       string
	readings      []domain.Reading
}

func newLedger(store domain.UsageStore) *ledger { return &ledger{store: store, rev: -1} }

func (l *ledger) usage(provider string) *usage {
	u := l.providers[provider]
	if u == nil {
		u = &usage{bySeq: map[int64]*row{}, sessions: map[domain.SessionKey]*session{}, readings: map[string]*series{},
			latest: map[[2]string][]domain.StoredReading{}, resets: map[[2]string]domain.StoredReading{},
			first: map[string]int64{}, last: map[string]int64{}}
		l.providers[provider] = u
	}
	return u
}

// refresh brings the ledger up to the last push.
func (l *ledger) refresh(ctx context.Context, now int64) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	// What is read here serves every later question, so a caller that hangs up
	// doesn't stop it half-way.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), refreshTimeout)
	defer cancel()
	if l.rev < 0 {
		return l.load(ctx, now)
	}
	changes, err := l.store.ChangesAfter(ctx, l.rev)
	if err != nil || changes.Rev == l.rev {
		return err
	}
	if l.counted(changes) {
		return l.load(ctx, now)
	}
	if err := l.apply(ctx, changes, now); err != nil {
		l.rev = -1 // half applied: read it all again
		return err
	}
	return nil
}

// counted reports whether the ledger has a response that turned out to be a
// copy of what a turn counts. That is rare enough to read everything again.
func (l *ledger) counted(c domain.Changes) bool {
	return slices.ContainsFunc(c.Messages, func(m domain.StoredMessage) bool {
		u := l.providers[m.Provider]
		return m.Copy && u != nil && u.bySeq[m.Seq] != nil
	})
}

func (l *ledger) load(ctx context.Context, now int64) error {
	snap, err := l.store.Snapshot(ctx, now-domain.ReportRows, now-domain.ReportReadings)
	if err != nil {
		return err
	}
	fresh := l.memory == nil
	l.providers = map[string]*usage{}
	for _, a := range snap.Accounts {
		u := l.usage(a.Provider)
		u.last[a.Account] = a.Last
		if a.First > 0 {
			u.first[a.Account] = a.First
		}
	}
	for _, r := range snap.Latest {
		l.usage(r.Provider).note(r)
	}
	for _, r := range snap.Resets {
		l.usage(r.Provider).note(r)
	}
	if fresh {
		l.shares = snap.Shares
		l.memory, l.dirty = map[domain.WindowKey]*domain.WindowMemory{}, map[domain.WindowKey]bool{}
		for key, m := range snap.Memory {
			l.memory[key] = &m
		}
	}
	if err := l.apply(ctx, snap.Changes, now); err != nil {
		l.rev = -1
		return err
	}
	return nil
}

// note keeps r if it is the newest of its account and window. Those of one
// moment are all kept.
func (u *usage) note(r domain.StoredReading) {
	if r.Account == "" {
		return
	}
	key := [2]string{r.Account, r.Window}
	same := func(o domain.StoredReading) bool { return o.Seq == r.Seq }
	if old := u.latest[key]; len(old) == 0 || r.At > old[0].At {
		u.latest[key] = []domain.StoredReading{r}
	} else if r.At == old[0].At && !slices.ContainsFunc(old, same) {
		u.latest[key] = append(slices.Clone(old), r)
	}
	if old := u.resets[key]; r.ResetsAt > 0 && (r.At > old.At || (r.At == old.At && r.Seq > old.Seq)) {
		if old.ResetsAt != r.ResetsAt {
			u.schedule++
		}
		u.resets[key] = r
	}
}

func (l *ledger) apply(ctx context.Context, c domain.Changes, now int64) error {
	type place struct {
		u        *usage
		provider string
	}
	touched := map[*session]place{}
	sorted := map[*usage]int{} // how many rows were there before
	changed := map[*series]bool{}
	since := now - domain.ReportRows
	for i := range c.Messages {
		m := &c.Messages[i]
		if m.Copy {
			continue
		}
		u := l.usage(m.Provider)
		if m.Account != "" {
			if !m.Failed {
				u.last[m.Account] = max(u.last[m.Account], m.At)
			}
			if first, ok := u.first[m.Account]; m.Session != nil && (!ok || m.At < first) {
				u.first[m.Account] = m.At
			}
		}
		var s *session
		if m.Session != nil {
			s = u.session(domain.SessionKey{Machine: m.Machine, Session: *m.Session})
			// An old response can still say whose a later one was.
			touched[s] = place{u, m.Provider}
		}
		if m.At < since {
			continue
		}
		r := &row{seq: m.Seq, id: m.ID, account: m.Account, session: s, UsageRow: domain.UsageRow{
			At: m.At, Project: m.Project, Model: text(m.Model), Family: text(m.Family), Tokens: m.Tokens, Units: m.Tokens.Units()}}
		if old := u.bySeq[m.Seq]; old != nil {
			// Reports may be reading the old row, so it is replaced.
			u.rows[slices.Index(u.rows, old)] = r
			if s != nil {
				s.rows[slices.Index(s.rows, old)] = r
			}
		} else {
			if _, ok := sorted[u]; !ok {
				sorted[u] = len(u.rows)
			}
			u.rows = append(u.rows, r)
			if s != nil {
				s.rows = append(s.rows, r)
			}
		}
		u.bySeq[m.Seq] = r
	}
	for i := range c.Readings {
		r := c.Readings[i]
		u := l.usage(r.Provider)
		u.note(r)
		if r.At < now-domain.ReportReadings {
			continue
		}
		in := u.readings[r.Window]
		if in == nil {
			in = &series{credible: map[string]credible{}, versions: map[string]int{}}
			u.readings[r.Window] = in
		}
		kept := &reading{StoredReading: r, owner: owner{name: r.Account}}
		in.readings = append(in.readings, kept)
		changed[in] = true
		if r.Account != "" {
			in.versions[r.Account]++
		} else {
			in.version++
			in.matched = in.matched || r.Source == domain.SourceLimit
		}
		if r.Account == "" && r.Session != "" {
			s := u.session(domain.SessionKey{Machine: r.Machine, Session: r.Session})
			s.readings = append(s.readings, kept)
			touched[s] = place{u, r.Provider}
		}
	}
	for u, n := range sorted {
		// Only what is later than the first new row can be out of place.
		first := u.rows[n].At
		for _, r := range u.rows[n:] {
			first = min(first, r.At)
		}
		from := sort.Search(n, func(i int) bool { return u.rows[i].At > first })
		slices.SortStableFunc(u.rows[from:], func(a, b *row) int { return cmp.Compare(a.At, b.At) })
	}
	for in := range changed {
		slices.SortStableFunc(in.readings, func(a, b *reading) int { return cmp.Compare(a.At, b.At) })
	}
	for _, u := range l.providers {
		u.prune(since, now-domain.ReportReadings)
	}
	for s, p := range touched {
		if err := l.attribute(ctx, p.provider, p.u, s); err != nil {
			return err
		}
	}
	for provider, count := range c.Shares {
		if l.shares[provider] != count {
			l.forget(provider)
			l.shares[provider] = count
		}
	}
	l.rev = c.Rev
	return nil
}

func text(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func (u *usage) session(key domain.SessionKey) *session {
	s := u.sessions[key]
	if s == nil {
		s = &session{key: key}
		u.sessions[key] = s
	}
	return s
}

// prune drops what no report reads any more, a day's worth at a time.
func (u *usage) prune(rowsSince, readingsSince int64) {
	if len(u.rows) > 0 && u.rows[0].At < rowsSince-domain.Day {
		cut := sort.Search(len(u.rows), func(i int) bool { return u.rows[i].At >= rowsSince })
		for _, r := range u.rows[:cut] {
			delete(u.bySeq, r.seq)
		}
		u.rows = slices.Clone(u.rows[cut:])
		for key, s := range u.sessions {
			s.rows = slices.DeleteFunc(s.rows, func(r *row) bool { return r.At < rowsSince })
			s.readings = slices.DeleteFunc(s.readings, func(r *reading) bool { return r.At < readingsSince })
			if len(s.rows)+len(s.readings) == 0 {
				delete(u.sessions, key)
			}
		}
	}
	for _, in := range u.readings {
		if len(in.readings) > 0 && in.readings[0].At < readingsSince-domain.Day {
			in.readings = slices.DeleteFunc(in.readings, func(r *reading) bool { return r.At < readingsSince })
			in.version++
		}
	}
}

// attribute works out whose each row and reading of a session is.
func (l *ledger) attribute(ctx context.Context, provider string, u *usage, s *session) error {
	slices.SortFunc(s.rows, func(a, b *row) int { return cmp.Or(cmp.Compare(a.At, b.At), cmp.Compare(a.id, b.id)) })
	// at is the account at a moment, by the rows there are or else the store.
	at := func(moment int64) (owner, error) {
		end := sort.Search(len(s.rows), func(i int) bool { return s.rows[i].At > moment })
		for i := end - 1; i >= 0; i-- {
			if s.rows[i].account != "" {
				return owner{name: s.rows[i].account}, nil
			}
		}
		name, after, err := l.store.SessionAccount(ctx, provider, s.key, moment)
		return owner{name, after}, err
	}
	for i, r := range s.rows {
		own := owner{name: r.account}
		switch {
		// Of two accounts in one millisecond, the last one stands.
		case r.account != "" && (i+1 == len(s.rows) || s.rows[i+1].At > r.At):
		case r.account == "" && i > 0 && s.rows[i-1].At < r.At && (i+1 == len(s.rows) || s.rows[i+1].At > r.At) && !s.rows[i-1].guess && s.rows[i-1].name != "":
			own = s.rows[i-1].owner
		default:
			var err error
			if own, err = at(r.At); err != nil {
				return err
			}
		}
		r.owner = own
	}
	for _, r := range s.readings {
		own, err := at(r.At)
		if err != nil {
			return err
		}
		if own != r.owner {
			r.owner = own
			u.readings[r.Window].version++
		}
	}
	return nil
}

// is reports whether o is account, by its name in the fleet.
func (u *usage) is(o owner, account string, at int64, aliases domain.Aliases) bool {
	return o.name != "" && aliases.Of(o.name) == account && (!o.guess || u.firstOf(account, aliases) <= at)
}

func (u *usage) firstOf(account string, aliases domain.Aliases) int64 {
	first := int64(domain.MaxTime)
	for name, at := range u.first {
		if aliases.Of(name) == account {
			first = min(first, at)
		}
	}
	return first
}

// accounts are the ones that machines named, by their names in the fleet.
func (u *usage) accounts(aliases domain.Aliases) map[string]bool {
	names := map[string]bool{}
	for name := range u.first {
		names[aliases.Of(name)] = true
	}
	for key := range u.latest {
		names[aliases.Of(key[0])] = true
	}
	return names
}

// raw lists what machines call an account.
func (u *usage) raw(account string, aliases domain.Aliases) []string {
	var names []string
	for name := range u.first {
		if aliases.Of(name) == account {
			names = append(names, name)
		}
	}
	return names
}

// tokenUse adds up the rolling windows that end at now.
func (u *usage) tokenUse(now int64) []domain.TokenUse {
	uses := map[string]*domain.TokenUse{}
	for name, last := range u.last {
		uses[name] = &domain.TokenUse{Account: name, LastAt: last}
	}
	first := sort.Search(len(u.rows), func(i int) bool { return u.rows[i].At > now-domain.TokensLong })
	for _, r := range u.rows[first:] {
		if r.At > now {
			break
		}
		if use := uses[r.account]; use != nil {
			use.InLong += r.Tokens.Total()
			if r.At > now-domain.TokensShort {
				use.InShort += r.Tokens.Total()
			}
		}
	}
	list := make([]domain.TokenUse, 0, len(uses))
	for _, use := range uses {
		list = append(list, *use)
	}
	return list
}

// accountRows are an account's rows of the last month, oldest first.
func (u *usage) accountRows(account string, now int64, aliases domain.Aliases) []*domain.UsageRow {
	mine := map[owner]bool{}
	first := sort.Search(len(u.rows), func(i int) bool { return u.rows[i].At >= now-domain.ReportRows })
	rows := make([]*domain.UsageRow, 0, len(u.rows)-first)
	from := u.firstOf(account, aliases)
	for _, r := range u.rows[first:] {
		is, ok := mine[r.owner]
		if !ok {
			is = r.name != "" && aliases.Of(r.name) == account
			mine[r.owner] = is
		}
		if is && (!r.guess || from <= r.At) {
			rows = append(rows, &r.UsageRow)
		}
	}
	return rows
}

// accountReadings are the credible readings of an account's window. Working
// them out is slow, so the answer is kept until the readings change.
func (u *usage) accountReadings(p *domain.Provider, spec *domain.WindowSpec, account string, now int64, aliases domain.Aliases, aliasText string) (kept []domain.Reading, save func()) {
	in := u.readings[spec.ID]
	if in == nil {
		return nil, func() {}
	}
	from := sort.Search(len(in.readings), func(i int) bool { return in.readings[i].At >= now-domain.ReportReadings })
	version := in.version
	for name, n := range in.versions {
		if aliases.Of(name) == account {
			version += n
		}
	}
	if in.matched {
		version += u.schedule
	}
	if c, ok := in.credible[account]; ok && c.version == version && c.from == from && c.aliases == aliasText {
		return c.readings, func() {}
	}
	var mine []domain.Reading
	for _, r := range in.readings[from:] {
		is := u.is(r.owner, account, r.At, aliases)
		if r.Account == "" && r.Source == domain.SourceLimit {
			if holder := u.holder(p, r.ResetsAt, aliases); holder != "" {
				is = holder == account
			}
		}
		if is {
			mine = append(mine, r.Reading)
		}
	}
	kept = domain.Credible(mine, spec.Length)
	return kept, func() { in.credible[account] = credible{version, from, aliasText, kept} }
}

// holder is the account whose primary window's schedule a reset matches.
func (u *usage) holder(p *domain.Provider, resetsAt int64, aliases domain.Aliases) string {
	primary := p.Window(p.Primary())
	newest := map[string]domain.StoredReading{}
	for key, r := range u.resets {
		name := aliases.Of(key[0])
		if old, ok := newest[name]; key[1] == primary.ID && (!ok || r.At > old.At || (r.At == old.At && r.Seq > old.Seq)) {
			newest[name] = r
		}
	}
	names := make([]string, 0, len(newest))
	for name := range newest {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		offset := (resetsAt - newest[name].ResetsAt) % primary.Length
		if offset < 0 {
			offset += primary.Length
		}
		if min(offset, primary.Length-offset) < 2*domain.Hour {
			return name
		}
	}
	return ""
}

// recall copies what the last reports of an account's windows left. The caller
// holds l.mu.
func (l *ledger) recall(p *domain.Provider, account string) (now, before map[string]*domain.WindowMemory) {
	now, before = map[string]*domain.WindowMemory{}, map[string]*domain.WindowMemory{}
	for _, w := range p.Windows {
		m := l.memory[domain.WindowKey{Provider: p.ID, Account: account, Window: w.ID}]
		before[w.ID], now[w.ID] = m, &domain.WindowMemory{}
		if m != nil {
			now[w.ID] = m.Clone()
		}
	}
	return now, before
}

// remember keeps what a report left, unless another one came first.
func (l *ledger) remember(provider, account string, now, before map[string]*domain.WindowMemory, forget bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if forget {
		l.forget(provider)
		before = nil
	}
	for window, m := range now {
		key := domain.WindowKey{Provider: provider, Account: account, Window: window}
		if before == nil || l.memory[key] == before[window] {
			l.memory[key] = m
			l.dirty[key] = true
		}
	}
}

// forget drops the shares of all the provider's accounts. The fits stay.
func (l *ledger) forget(provider string) {
	for key, m := range l.memory {
		if key.Provider == provider {
			l.memory[key] = &domain.WindowMemory{Fit: m.Fit, FitAt: m.FitAt}
			l.dirty[key] = true
		}
	}
}

// flush stores what reports remember. Losing the last of it to a crash costs
// nothing but that shares are worked out again.
func (l *ledger) flush(ctx context.Context) error {
	l.mu.Lock()
	memory := make(map[domain.WindowKey]domain.WindowMemory, len(l.dirty))
	for key := range l.dirty {
		memory[key] = *l.memory[key]
	}
	shares := make(map[string]int64, len(l.shares))
	for provider, count := range l.shares {
		shares[provider] = count
	}
	l.dirty = map[domain.WindowKey]bool{}
	l.mu.Unlock()
	if len(memory) == 0 {
		return nil
	}
	err := l.store.SaveMemory(ctx, memory, shares)
	if err != nil {
		l.mu.Lock()
		for key := range memory {
			l.dirty[key] = true
		}
		l.mu.Unlock()
	}
	return err
}

const (
	flushEvery     = 15 * time.Second
	refreshTimeout = time.Minute // enough to load a long history
)
