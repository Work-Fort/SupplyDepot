// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"errors"

	"github.com/Work-Fort/SupplyDepot/internal/domain"
)

var _ domain.PreferenceStore = (*Store)(nil)

// UserPreferences implements domain.PreferenceStore.
func (s *Store) UserPreferences(ctx context.Context, p domain.Principal) (prefs domain.UserPreferences, err error) {
	err = s.read.QueryRowContext(ctx,
		"SELECT monthly_target_usd_micros FROM user_preferences WHERE principal_type = ? AND principal = ?",
		string(p.Type), p.Name).Scan(&prefs.MonthlyTargetUSDMicros)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.UserPreferences{}, nil
	}
	return prefs, err
}

// SaveUserPreferences implements domain.PreferenceStore.
func (s *Store) SaveUserPreferences(ctx context.Context, p domain.Principal, prefs domain.UserPreferences, at int64) error {
	_, err := s.write.ExecContext(ctx, `INSERT INTO user_preferences (principal_type, principal, monthly_target_usd_micros, updated_at)
		VALUES (?, ?, ?, ?) ON CONFLICT (principal_type, principal) DO UPDATE
		SET monthly_target_usd_micros = excluded.monthly_target_usd_micros, updated_at = excluded.updated_at`,
		string(p.Type), p.Name, prefs.MonthlyTargetUSDMicros, at)
	return err
}
