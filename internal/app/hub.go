// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/Work-Fort/SupplyDepot/internal/domain"
)

// defaultFreshFor is how long a reading is fresh enough to route work by,
// unless the settings say otherwise.
const defaultFreshFor = 6 * domain.Hour

// ErrStore means that the database didn't answer.
var ErrStore = errors.New("the database does not answer")

// ErrBudgets means that the budgets can't be read, so nothing is decided.
var ErrBudgets = errors.New("the budgets can't be read")

// UnknownError says that there is no such provider or account.
type UnknownError struct {
	Provider string // "" when it is the provider that isn't known
	Known    []string
}

func (e *UnknownError) Error() string {
	there := "none"
	if len(e.Known) > 0 {
		there = strings.Join(e.Known, ", ")
	}
	if e.Provider == "" {
		return "No such provider; there are: " + there
	}
	return fmt.Sprintf("No such account of %s; there are: %s", e.Provider, there)
}

// Hub takes in what machines push and answers how much of each plan is left.
type Hub struct {
	store     domain.UsageStore
	providers []domain.Provider
	ledger    *ledger
	now       func() time.Time
}

// NewHub returns a Hub over store. now is the clock.
func NewHub(store domain.UsageStore, now func() time.Time) *Hub {
	return &Hub{store: store, providers: domain.Providers(), ledger: newLedger(store), now: now}
}

// Warm reads the recent usage, so that the first question doesn't wait for it.
func (h *Hub) Warm(ctx context.Context) error { return h.ledger.refresh(ctx, h.now().UnixMilli()) }

// Run stores what reports remember from time to time, and once more when ctx
// ends.
func (h *Hub) Run(ctx context.Context) {
	tick := time.NewTicker(flushEvery)
	defer tick.Stop()
	for done := false; !done; {
		select {
		case <-ctx.Done():
			done = true
		case <-tick.C:
		}
		flush, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		if err := h.ledger.flush(flush); err != nil {
			slog.Warn("store the reports' memory", "err", err)
		}
		cancel()
	}
}

// Ingest stores what is well-formed of a push that names its machine, and
// counts the rest as refused. A machine can only report limits of accounts
// that it is known to use: by its responses, in this push or an earlier one, or
// else by its turns. The latter takes a certificate, since anyone with an
// access key can name any machine. A limit can come before either does; it then
// waits for it.
//
// Trusted limits need no such proof, but have to say when they end, and that
// must be still to come.
func (h *Hub) Ingest(ctx context.Context, b domain.Batch) (domain.IngestCount, error) {
	kept, refused := b.WellFormed()
	count := domain.IngestCount{Refused: refused}
	now := h.now().UnixMilli()
	own := map[[2]string]bool{}
	for _, m := range kept.Messages {
		own[[2]string{m.Provider, m.Account}] = true
	}
	var limits []domain.Limit
	for _, l := range kept.Limits {
		if b.TrustedLimits {
			end := l.Deadline()
			if end <= now {
				count.Refused++
				continue
			}
			if l.Provider == domain.TokenProvider {
				l.ResetsAt = end // else it would last 5 hours at least
			}
			limits = append(limits, l)
			continue
		}
		key := [2]string{l.Provider, l.Account}
		uses, known := own[key]
		if !known {
			var err error
			if uses, err = h.store.HasUsage(ctx, l.Provider, l.Account, b.Machine); err != nil {
				return count, fmt.Errorf("%w: %w", ErrStore, err)
			}
			own[key] = uses
		}
		switch {
		case uses:
			limits = append(limits, l)
		case b.Proven:
			kept.Unproven = append(kept.Unproven, l)
		default:
			count.Refused++
		}
	}
	kept.Limits = limits
	written, err := h.store.Ingest(ctx, kept, now)
	if err != nil {
		return count, fmt.Errorf("%w: %w", ErrStore, err)
	}
	count.Written = written
	count.Refused += written.Expired
	count.Duplicates = kept.Len() - written.Messages - written.Readings - written.Limits - written.Expired
	return count, nil
}

// Turn stores a finished turn, and reports whether it is new. Its Source is the
// sender by its certificate.
func (h *Hub) Turn(ctx context.Context, t domain.Turn) (bool, error) {
	t.Provider = domain.CanonicalProvider(t.Provider)
	added, err := h.store.RecordTurn(ctx, t, h.now().UnixMilli())
	if err != nil {
		return false, fmt.Errorf("%w: %w", ErrStore, err)
	}
	return added, nil
}

// view is what one question is answered from, all of one moment.
type view struct {
	now, freshFor int64
	aliases       domain.Aliases
	aliasText     string
	settings      map[string]string
	pools         []domain.Pool
}

func (v *view) pool(provider, account string) *domain.Pool {
	for i := range v.pools {
		if v.pools[i].Provider == provider && v.pools[i].Account == account {
			return &v.pools[i]
		}
	}
	return nil
}

func (h *Hub) look(ctx context.Context) (*view, error) {
	v := &view{now: h.now().UnixMilli()}
	var err error
	if v.settings, err = h.store.Settings(ctx); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrStore, err)
	}
	v.freshFor = freshFor(v.settings)
	v.aliasText = v.settings[domain.SettingAliases]
	v.aliases = domain.ParseAliases(v.aliasText)
	limits, err := h.store.LatestLimits(ctx, "")
	if err == nil {
		err = h.ledger.refresh(ctx, v.now)
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrStore, err)
	}
	h.ledger.mu.RLock()
	defer h.ledger.mu.RUnlock()
	in := domain.MeteredInput{Answered: map[domain.AccountKey]int64{}}
	var tokenLimits []domain.Limit
	for _, l := range limits {
		if l.Provider == domain.TokenProvider {
			tokenLimits = append(tokenLimits, l)
		} else {
			in.Limits = append(in.Limits, l)
		}
	}
	for provider, u := range h.ledger.providers {
		if provider == domain.TokenProvider {
			continue // its plan has no readings, whatever a machine says
		}
		for account, at := range u.last {
			in.Answered[domain.AccountKey{Provider: provider, Account: account}] = at
		}
		for _, readings := range u.latest {
			for _, r := range readings {
				in.Readings = append(in.Readings, r.Reading)
			}
		}
	}
	var uses []domain.TokenUse
	if u := h.ledger.providers[domain.TokenProvider]; u != nil {
		uses = u.tokenUse(v.now)
	}
	v.pools = append(domain.MeteredPools(in, v.aliases, v.now, v.freshFor, h.providers),
		domain.TokenPools(domain.TokenProvider, uses, tokenLimits, domain.ParseTokenCaps(v.settings[domain.SettingTokenCaps]),
			v.aliases, v.now, v.freshFor)...)
	slices.SortFunc(v.pools, func(a, b domain.Pool) int { return strings.Compare(a.ID, b.ID) })
	return v, nil
}

// PoolsAnswer is every pool, and the one to route work to.
type PoolsAnswer struct {
	At, FreshFor int64
	Pools        []domain.Pool // by ID
	Recommended  string        // "" when no pool is fresh
}

// Pools answers how much is left in each pool.
func (h *Hub) Pools(ctx context.Context) (*PoolsAnswer, error) {
	v, err := h.look(ctx)
	if err != nil {
		return nil, err
	}
	return &PoolsAnswer{At: v.now, FreshFor: v.freshFor, Pools: v.pools, Recommended: domain.Recommended(v.pools)}, nil
}

func (h *Hub) budgets(v *view) (*domain.Budgets, error) {
	b, err := domain.ParseBudgets(v.settings[domain.SettingBudgets])
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrBudgets, err)
	}
	return b, nil
}

func (h *Hub) provider(id string) (*domain.Provider, error) {
	var known []string
	for i := range h.providers {
		if h.providers[i].ID == id {
			return &h.providers[i], nil
		}
		known = append(known, h.providers[i].ID)
	}
	slices.Sort(known)
	return nil, &UnknownError{Known: known}
}

func names(set map[string]bool) []string {
	list := make([]string, 0, len(set))
	for name := range set {
		if name != "" {
			list = append(list, name)
		}
	}
	slices.Sort(list)
	return list
}

// report builds an account's report from the ledger. totals, if any, are its
// projects' over all time.
func (h *Hub) report(ctx context.Context, v *view, b *domain.Budgets, provider, account, project string, totals []domain.ProjectTotal) (*domain.Report, error) {
	p, err := h.provider(provider)
	if err != nil {
		return nil, err
	}
	l := h.ledger
	l.mu.RLock()
	u := l.providers[provider]
	if u == nil {
		u = &usage{}
	}
	if known := u.accounts(v.aliases); !known[account] {
		l.mu.RUnlock()
		return nil, &UnknownError{Provider: provider, Known: names(known)}
	}
	in := domain.ReportInput{Provider: *p, Account: account, Now: v.now, Budgets: b, Directory: project, Totals: totals,
		Rows: u.accountRows(account, v.now, v.aliases), Readings: map[string][]domain.Reading{}}
	var saves []func()
	for i := range p.Windows {
		readings, save := u.accountReadings(p, &p.Windows[i], account, v.now, v.aliases, v.aliasText)
		in.Readings[p.Windows[i].ID] = readings
		saves = append(saves, save)
	}
	memory, before := l.recall(p, account)
	raw := u.raw(account, v.aliases)
	l.mu.RUnlock()

	if totals == nil {
		if in.Totals, err = h.olderParents(ctx, provider, project, raw); err != nil {
			return nil, err
		}
	}
	in.Memory = memory
	report, forget := domain.BuildReport(in)
	l.remember(provider, account, memory, before, forget)
	l.mu.Lock()
	for _, save := range saves {
		save()
	}
	l.mu.Unlock()
	return report, nil
}

// olderParents finds the projects that contain project, a path, and that the
// account used at any time. A question about a folder is one about the project
// it is in, though that wasn't used lately.
func (h *Hub) olderParents(ctx context.Context, provider, project string, accounts []string) ([]domain.ProjectTotal, error) {
	var found []domain.ProjectTotal
	for path := project; path != ""; {
		used, err := h.store.ProjectUsed(ctx, provider, path, accounts)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrStore, err)
		}
		if used {
			found = append(found, domain.ProjectTotal{Project: path})
		}
		path = path[:max(0, strings.LastIndexByte(path, '/'))]
	}
	return found, nil
}

// BudgetQuestion asks whether work of a priority may start for a project on an
// account. Project is "" for work that is no project's.
type BudgetQuestion struct {
	Provider, Account, Project, Group string
	Priority                          domain.Priority
}

// Budget answers a BudgetQuestion.
func (h *Hub) Budget(ctx context.Context, q BudgetQuestion) (domain.Decision, error) {
	v, err := h.look(ctx)
	if err != nil {
		return domain.Decision{}, err
	}
	b, err := h.budgets(v)
	if err != nil {
		return domain.Decision{}, err
	}
	d, _, err := h.decide(ctx, v, b, q)
	return d, err
}

func (h *Hub) decide(ctx context.Context, v *view, b *domain.Budgets, q BudgetQuestion) (domain.Decision, *domain.Report, error) {
	pool := v.pool(q.Provider, q.Account)
	if q.Provider == domain.TokenProvider {
		if pool == nil {
			return domain.Decision{}, nil, &UnknownError{Provider: q.Provider, Known: names(v.accounts(q.Provider))}
		}
		return domain.DecideByLimit(*pool, q.Priority), nil, nil
	}
	project := b.Resolve(q.Project)
	report, err := h.report(ctx, v, b, q.Provider, q.Account, project, nil)
	var unknown *UnknownError
	if errors.As(err, &unknown) && pool != nil && pool.Limited {
		return domain.DecideByLimit(*pool, q.Priority), nil, nil // there is nothing but its limit to report
	}
	if err != nil {
		return domain.Decision{}, nil, err
	}
	return report.Decide(report.Project(project), q.Priority, q.Group, pool), report, nil
}

func (v *view) accounts(provider string) map[string]bool {
	known := map[string]bool{}
	for _, p := range v.pools {
		if p.Provider == provider {
			known[p.Account] = true
		}
	}
	return known
}

// SelectQuestion asks which of some accounts to start work on.
type SelectQuestion struct {
	Project        string
	Priority       domain.Priority
	Strategy       string
	AvoidColdStart bool
	Candidates     []domain.Candidate // at least one
}

// SelectAnswer is every candidate, best first, and the choice.
type SelectAnswer struct {
	Ranked    []domain.Ranked
	Selection domain.Selection
}

// Select answers a SelectQuestion.
func (h *Hub) Select(ctx context.Context, q SelectQuestion) (*SelectAnswer, error) {
	v, err := h.look(ctx)
	if err != nil {
		return nil, err
	}
	b, err := h.budgets(v)
	if err != nil {
		return nil, err
	}
	type decided struct {
		decision domain.Decision
		report   *domain.Report
		err      error
	}
	seen := map[domain.Candidate]decided{} // callers list an account once for each model
	a := &SelectAnswer{}
	for i, c := range q.Candidates {
		if c.Tier == domain.TierOverflow {
			a.Ranked = append(a.Ranked, domain.RankOverflow(c, i, q.Priority))
			continue
		}
		key := domain.Candidate{Provider: c.Provider, Account: c.Account, Group: c.Group}
		d, ok := seen[key]
		if !ok {
			d.decision, d.report, d.err = h.decide(ctx, v, b, BudgetQuestion{c.Provider, c.Account, q.Project, c.Group, q.Priority})
			seen[key] = d
		}
		var unknown *UnknownError
		switch {
		case errors.As(d.err, &unknown):
			a.Ranked = append(a.Ranked, domain.RankUnknown(c, i, q.Priority))
		case d.err != nil:
			return nil, d.err
		default:
			a.Ranked = append(a.Ranked, domain.RankKnown(c, i, d.decision, d.report, v.pool(c.Provider, c.Account)))
		}
	}
	domain.Rank(a.Ranked, q.Strategy, q.AvoidColdStart)
	a.Selection = domain.Choose(a.Ranked)
	return a, nil
}

// StatusAnswer is an account's report over every machine.
type StatusAnswer struct {
	Report   *domain.Report
	Machines map[string]int64 // when each last pushed
	Pool     *domain.Pool     // only of a plan that reports no percentages
}

// Status reports what an account's plan was used for, over its whole history.
func (h *Hub) Status(ctx context.Context, provider, account string) (*StatusAnswer, error) {
	v, err := h.look(ctx)
	if err != nil {
		return nil, err
	}
	a := &StatusAnswer{}
	if a.Machines, err = h.store.Machines(ctx); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrStore, err)
	}
	if provider == domain.TokenProvider {
		return h.tokenStatus(ctx, v, a, account)
	}
	b, err := h.budgets(v)
	if err != nil {
		return nil, err
	}
	h.ledger.mu.RLock()
	from, known := int64(0), false
	if u := h.ledger.providers[provider]; u != nil {
		from, known = u.firstOf(account, v.aliases), u.accounts(v.aliases)[account]
	}
	h.ledger.mu.RUnlock()
	totals := []domain.ProjectTotal{}
	if known {
		if totals, err = h.totals(ctx, provider, account, from, v.aliases); err != nil {
			return nil, err
		}
	}
	a.Report, err = h.report(ctx, v, b, provider, account, "", totals)
	return a, err
}

// totals adds up what each project ever used of an account, which first
// answered at from. Responses that don't name theirs go by the session, as in
// the ledger.
func (h *Hub) totals(ctx context.Context, provider, account string, from int64, aliases domain.Aliases) ([]domain.ProjectTotal, error) {
	totals := map[string]*domain.ProjectTotal{}
	add := func(m *domain.Message, owner string, guess bool) {
		if owner == "" || aliases.Of(owner) != account || (guess && m.At < from) {
			return
		}
		t := totals[m.Project]
		if t == nil {
			t = &domain.ProjectTotal{Project: m.Project}
			totals[m.Project] = t
		}
		t.Tokens.Add(m.Tokens)
		t.LastActive = max(t.LastActive, m.At)
	}
	var key domain.SessionKey
	var moment []domain.Message // those of one session and millisecond
	var before []domain.Message // those before the session's first account
	owner := ""
	flush := func() {
		for i := range moment {
			if moment[i].Account != "" {
				owner = moment[i].Account
			}
		}
		if owner == "" {
			before = append(before, moment...)
		} else {
			for i := range before {
				add(&before[i], owner, true)
			}
			before = before[:0]
			for i := range moment {
				add(&moment[i], owner, false)
			}
		}
		moment = moment[:0]
	}
	err := h.store.EachMessage(ctx, provider, func(m *domain.Message) {
		next := domain.SessionKey{Machine: m.Machine, Session: *m.Session}
		if len(moment) > 0 && (next != key || m.At != moment[0].At) {
			flush()
		}
		if next != key {
			key, owner, before = next, "", before[:0]
		}
		moment = append(moment, *m)
	})
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrStore, err)
	}
	flush()
	list := make([]domain.ProjectTotal, 0, len(totals))
	for _, t := range totals {
		list = append(list, *t)
	}
	return list, nil
}

func (h *Hub) tokenStatus(ctx context.Context, v *view, a *StatusAnswer, account string) (*StatusAnswer, error) {
	a.Pool = v.pool(domain.TokenProvider, account)
	projects := map[string]*domain.ProjectUsage{}
	known := v.accounts(domain.TokenProvider)
	err := h.store.TokenTotals(ctx, domain.TokenProvider, func(name, project, model string, t domain.Tokens, last int64) {
		if name = v.aliases.Of(name); name == "" {
			name = "unknown"
		}
		known[name] = true
		if name != account {
			return
		}
		p := projects[project]
		if p == nil {
			p = &domain.ProjectUsage{Path: project, Name: project, ByModel: map[string]*domain.Tokens{}}
			projects[project] = p
		}
		p.Total.Add(t)
		p.LastActive = max(p.LastActive, last)
		if model != "" {
			if p.ByModel[model] == nil {
				p.ByModel[model] = &domain.Tokens{}
			}
			p.ByModel[model].Add(t)
		}
	})
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrStore, err)
	}
	if len(projects) == 0 && a.Pool == nil {
		return nil, &UnknownError{Provider: domain.TokenProvider, Known: names(known)}
	}
	list := make([]*domain.ProjectUsage, 0, len(projects))
	for _, p := range projects {
		list = append(list, p)
	}
	a.Report = domain.TokenReport(account, v.now, list)
	return a, nil
}
