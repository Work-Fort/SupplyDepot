// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Work-Fort/SupplyDepot/internal/domain"
)

// ErrMonthlyTarget means that a monthly target isn't an amount to keep.
var ErrMonthlyTarget = fmt.Errorf("monthly_target_usd_micros must be from 1 to %d", int64(domain.MaxMonthlyTarget))

// ErrNoPreferences means that a caller may not have preferences, as it may see
// none of what they are for.
var ErrNoPreferences = errors.New("no permission to read reports or keep preferences for them")

// Preferences keeps what callers set for their own view of the usage reports.
type Preferences struct {
	store  domain.PreferenceStore
	access *Access
	now    func() time.Time
}

// NewPreferences returns Preferences over store, for whom access lets read
// reports. now is the clock.
func NewPreferences(store domain.PreferenceStore, access *Access, now func() time.Time) *Preferences {
	return &Preferences{store: store, access: access, now: now}
}

// Of are p's own preferences.
func (s *Preferences) Of(ctx context.Context, p domain.Principal) (domain.UserPreferences, error) {
	if err := s.check(ctx, p); err != nil {
		return domain.UserPreferences{}, err
	}
	prefs, err := s.store.UserPreferences(ctx, p)
	if err != nil {
		return domain.UserPreferences{}, fmt.Errorf("%w: %w", ErrStore, err)
	}
	return prefs, nil
}

// Save puts prefs in place of p's own.
func (s *Preferences) Save(ctx context.Context, p domain.Principal, prefs domain.UserPreferences) error {
	if err := s.check(ctx, p); err != nil {
		return err
	}
	if !prefs.Valid() {
		return ErrMonthlyTarget
	}
	if err := s.store.SaveUserPreferences(ctx, p, prefs, s.now().UnixMilli()); err != nil {
		return fmt.Errorf("%w: %w", ErrStore, err)
	}
	return nil
}

func (s *Preferences) check(ctx context.Context, p domain.Principal) error {
	refused, err := s.access.Refused(ctx, p, domain.CapReports)
	if err == nil && len(refused) > 0 {
		err = ErrNoPreferences
	}
	return err
}
