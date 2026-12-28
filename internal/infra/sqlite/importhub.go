// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/Work-Fort/SupplyDepot/internal/domain"
)

// hubSchema is the version of allot-hub's database that ImportHub reads, the
// one of allot 0.38.
const hubSchema = 17

// ImportHub copies the usage, keys, settings and reports' memory of an
// allot-hub database into an empty one. It only reads the file. It returns how
// many messages there were.
func (s *Store) ImportHub(ctx context.Context, path string) (messages int64, err error) {
	path, err = filepath.Abs(path)
	if err != nil {
		return 0, err
	}
	if _, err := os.Stat(path); err != nil {
		return 0, err
	}
	conn, err := s.write.Conn(ctx)
	if err != nil {
		return 0, err
	}
	defer conn.Close() //nolint:errcheck // back to the pool
	from := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro"}
	if _, err := conn.ExecContext(ctx, "ATTACH DATABASE ? AS hub", from.String()); err != nil {
		return 0, fmt.Errorf("open the hub's database: %w", err)
	}
	defer func() {
		_, detachErr := conn.ExecContext(context.WithoutCancel(ctx), "DETACH DATABASE hub")
		err = errors.Join(err, detachErr)
	}()
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback() //nolint:errcheck // does nothing after Commit

	var version int
	if err := tx.QueryRowContext(ctx, "PRAGMA hub.user_version").Scan(&version); err != nil {
		return 0, err
	}
	if version != hubSchema {
		return 0, fmt.Errorf("the hub's database has schema %d, not %d: run allot 0.38 on it first", version, hubSchema)
	}
	var used bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM main.messages) OR EXISTS (SELECT 1 FROM main.readings)
		OR EXISTS (SELECT 1 FROM main.machines) OR EXISTS (SELECT 1 FROM main.hub_keys)
		OR EXISTS (SELECT 1 FROM main.policy_revisions)`).Scan(&used); err != nil {
		return 0, err
	}
	if used {
		return 0, errors.New("the database already has usage, keys or a policy; a hub's is imported only into an empty one")
	}
	rev, err := bump(ctx, tx, "rev")
	if err != nil {
		return 0, err
	}
	// In the order of the hub's rows, which decides between equal times.
	res, err := tx.ExecContext(ctx, `INSERT INTO main.messages (provider, id, at, project, session, model, family,
			input, output, cw5m, cw1h, cr, account, machine, rev, known)
		SELECT m.provider, m.id, m.ts, IFNULL(k.key, m.project), m.session, m.model, m.family, IFNULL(m.input, 0),
			IFNULL(m.output, 0), IFNULL(m.cw5m, 0), IFNULL(m.cw1h, 0), IFNULL(m.cr, 0), IFNULL(m.account, ''),
			IFNULL(m.machine, ''), ?, (m.input IS NOT NULL) + 2 * (m.output IS NOT NULL) + 4 * (m.cw5m IS NOT NULL)
				+ 8 * (m.cw1h IS NOT NULL) + 16 * (m.cr IS NOT NULL)
		FROM hub.messages m LEFT JOIN hub.project_keys k ON k.path = m.project ORDER BY m.rowid`, rev)
	if err != nil {
		return 0, fmt.Errorf("import messages: %w", err)
	}
	if messages, err = res.RowsAffected(); err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO main.readings (provider, machine, account, at, source, window, percent,
			resets_at, session, rev)
		SELECT provider, machine, account, ts, source, window, percent, IFNULL(resets_at, 0), IFNULL(session, ''), ?
		FROM hub.readings ORDER BY rowid`, rev); err != nil {
		return 0, fmt.Errorf("import readings: %w", err)
	}
	for _, copied := range []string{
		`INSERT INTO main.limits (provider, account, at, machine, session, model, code, retry_at, resets_at)
			SELECT provider, account, ts, machine, session, model, code, retry_at, resets_at FROM hub.limits`,
		`INSERT INTO main.machines (machine, last_push) SELECT machine, last_push FROM hub.machines`,
		`INSERT INTO main.hub_keys (name, hash, created, revoked) SELECT name, hash, created, revoked FROM hub.hub_keys`,
	} {
		if _, err := tx.ExecContext(ctx, copied); err != nil {
			return 0, fmt.Errorf("import: %w", err)
		}
	}
	for _, key := range []string{domain.SettingBudgets, domain.SettingPolicy, domain.SettingAliases,
		domain.SettingFreshFor, domain.SettingTokenCaps} {
		if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO main.settings (key, value)
			SELECT key, value FROM hub.settings WHERE key = ?`, key); err != nil {
			return 0, fmt.Errorf("import settings: %w", err)
		}
	}
	if err := s.adoptHubPolicy(ctx, tx); err != nil {
		return 0, fmt.Errorf("import the policy: %w", err)
	}
	if err := importMemory(ctx, tx); err != nil {
		return 0, fmt.Errorf("import what reports remember: %w", err)
	}
	return messages, tx.Commit()
}

// importMemory brings the fits and shares, so that percentages that the hub
// already showed don't move.
func importMemory(ctx context.Context, tx *sql.Tx) error {
	memory := map[domain.WindowKey]*domain.WindowMemory{}
	at := func(key domain.WindowKey) *domain.WindowMemory {
		if memory[key] == nil {
			memory[key] = &domain.WindowMemory{}
		}
		return memory[key]
	}
	windows := map[string][]string{}
	for _, p := range domain.Providers() {
		for _, w := range p.Windows {
			windows[p.ID] = append(windows[p.ID], w.ID)
		}
	}
	err := each(ctx, tx, func(rows *sql.Rows) error {
		var key, value string
		if err := rows.Scan(&key, &value); err != nil {
			return err
		}
		name, isTime := strings.CutSuffix(strings.TrimPrefix(key, "fit."), ".at")
		for provider, ids := range windows {
			rest, ok := strings.CutPrefix(name, provider+".")
			if !ok {
				continue
			}
			for _, id := range ids {
				account, ok := strings.CutSuffix(rest, "."+id)
				if !ok {
					continue
				}
				m := at(domain.WindowKey{Provider: provider, Account: account, Window: id})
				if !isTime {
					return json.Unmarshal([]byte(value), &m.Fit)
				}
				var err error
				m.FitAt, err = strconv.ParseInt(value, 10, 64)
				return err
			}
		}
		return nil // of a window that is no more
	}, "SELECT key, value FROM hub.meta WHERE key GLOB 'fit.*'")
	if err != nil {
		return err
	}
	err = each(ctx, tx, func(rows *sql.Rows) error {
		var key domain.WindowKey
		var start int64
		if err := rows.Scan(&key.Provider, &key.Account, &key.Window, &start); err != nil {
			return err
		}
		at(key).Shares = domain.HeldShares{Start: start, Projects: map[string]domain.Share{}}
		return nil
	}, "SELECT provider, account, window, start FROM hub.share_windows")
	if err != nil {
		return err
	}
	err = each(ctx, tx, func(rows *sql.Rows) error {
		var key domain.WindowKey
		var project string
		var family sql.NullString
		var percent float64
		var units sql.NullFloat64
		if err := rows.Scan(&key.Provider, &key.Account, &key.Window, &project, &percent, &family, &units); err != nil {
			return err
		}
		share, ok := at(key).Shares.Projects[project]
		if !ok {
			share = domain.Share{Percent: percent, Counted: map[string]float64{}}
			at(key).Shares.Projects[project] = share
		}
		if family.Valid {
			share.Counted[family.String] = units.Float64
		}
		return nil
	}, `SELECT s.provider, s.account, s.window, s.project, s.percent, u.family, u.units
		FROM hub.shares s JOIN hub.share_windows USING (provider, account, window)
		LEFT JOIN hub.share_units u USING (provider, account, window, project)`)
	if err != nil {
		return err
	}
	for key, m := range memory {
		data, err := json.Marshal(m)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO main.window_memory (provider, account, window, data)
			VALUES (?, ?, ?, ?)`, key.Provider, key.Account, key.Window, string(data)); err != nil {
			return err
		}
	}
	return nil
}
