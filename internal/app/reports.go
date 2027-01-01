// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/Work-Fort/SupplyDepot/internal/domain"
)

// ErrNoReports means that a caller may read no usage reports at all.
var ErrNoReports = errors.New("no permission to read reports")

// ErrTeamsUnknown means that Hive didn't say lately who is in which team, so a
// report for a team's members would wrongly be empty.
var ErrTeamsUnknown = errors.New("Team memberships are not available right now") //nolint:staticcheck // ST1005: the UI shows it as it is

// The sizes of a report's pages.
const (
	defaultPage = 100
	maxPage     = 500
)

// Reports answers who used what.
type Reports struct {
	store  domain.ReportStore
	access *Access
	now    func() time.Time
}

// NewReports returns Reports over store, of what access lets callers read. now
// is the clock.
func NewReports(store domain.ReportStore, access *Access, now func() time.Time) *Reports {
	return &Reports{store: store, access: access, now: now}
}

// UsageQuestion asks for a page of a usage report.
type UsageQuestion struct {
	domain.UsageQuery                  // Scope and Accounts are filled in
	Account           string           // by its name in the fleet
	PageSize          int              // 0 for the default
	After             *domain.UsageKey // the last key of the page before; nil for the first page
}

// UsageRow is the usage of one key.
type UsageRow struct {
	Key domain.UsageKey
	Sum domain.UsageSum
}

// UsageAnswer is a page of a usage report. Totals are over all pages.
type UsageAnswer struct {
	Rows       []UsageRow
	Totals     domain.UsageSum
	More       bool
	At         int64
	LastStored int64 // 0 when not known
	Fresh      bool  // false when LastStored isn't known
}

// Usage answers a UsageQuestion with what p may read now.
func (r *Reports) Usage(ctx context.Context, p domain.Principal, q UsageQuestion) (*UsageAnswer, error) {
	var err error
	if q.Scope, err = r.access.reportScope(ctx, p); err != nil {
		return nil, err
	}
	settings, err := r.store.Settings(ctx)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrStore, err)
	}
	aliases := domain.ParseAliases(settings[domain.SettingAliases])
	if q.Account != "" {
		q.Accounts = aliases.Names(aliases.Of(q.Account))
	}
	a := &UsageAnswer{At: r.now().UnixMilli()}
	sums := map[domain.UsageKey]*domain.UsageSum{}
	err = r.store.SumUsage(ctx, q.UsageQuery, func(k domain.UsageKey, s domain.UsageSum) {
		if q.By == domain.ByAccount {
			if k.Account = aliases.Of(k.Account); k.Value == "" || k.Account == "" {
				k = domain.UsageKey{}
			}
		}
		if sums[k] == nil {
			sums[k] = &domain.UsageSum{}
		}
		sums[k].Add(s)
		a.Totals.Add(s)
	})
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrStore, err)
	}
	if a.LastStored, err = r.store.LastStored(ctx, q.Scope); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrStore, err)
	}
	a.Fresh = a.LastStored > 0 && a.At-a.LastStored <= freshFor(settings)
	for k, s := range sums {
		if q.After == nil || k.Compare(*q.After) > 0 {
			a.Rows = append(a.Rows, UsageRow{k, *s})
		}
	}
	slices.SortFunc(a.Rows, func(x, y UsageRow) int { return x.Key.Compare(y.Key) })
	size := q.PageSize
	if size <= 0 {
		size = defaultPage
	}
	if size = min(size, maxPage); len(a.Rows) > size {
		a.Rows, a.More = a.Rows[:size], true
	}
	return a, nil
}

// freshFor is how long usage stays fresh, by the settings.
func freshFor(settings map[string]string) int64 {
	if ms, err := strconv.ParseInt(settings[domain.SettingFreshFor], 10, 64); err == nil && ms > 0 {
		return ms
	}
	return defaultFreshFor
}

// reportScope is the usage that p may read in reports.
func (a *Access) reportScope(ctx context.Context, p domain.Principal) (domain.UsageScope, error) {
	refused, err := a.Refused(ctx, p, domain.CapRead, domain.CapReports)
	switch {
	case err != nil:
		return domain.UsageScope{}, err
	case !slices.Contains(refused, domain.CapRead):
		return domain.UsageScope{All: true}, nil
	case slices.Contains(refused, domain.CapReports):
		return domain.UsageScope{}, ErrNoReports
	}
	teams := a.teams.Current()
	if teams == nil {
		return domain.UsageScope{}, ErrTeamsUnknown
	}
	scope := domain.UsageScope{Teams: teams.TeamsOf(p)}
	if p.Type == domain.PrincipalMTLS {
		scope.Sender = p.Name
	}
	return scope, nil
}
