// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/Work-Fort/SupplyDepot/internal/domain"
)

var (
	_ domain.UsageStore = (*Store)(nil)
	_ domain.KeyStore   = (*Store)(nil)
)

// each runs a query and calls scan for every row.
func each(ctx context.Context, q querier, scan func(*sql.Rows) error, query string, args ...any) error {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close() //nolint:errcheck // rows.Err has the error
	for rows.Next() {
		if err := scan(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func bump(ctx context.Context, tx *sql.Tx, counter string) (value int64, err error) {
	err = tx.QueryRowContext(ctx, `INSERT INTO counters (name, value) VALUES (?, 1)
		ON CONFLICT (name) DO UPDATE SET value = value + 1 RETURNING value`, counter).Scan(&value)
	return value, err
}

const sharesCounter = "shares."

// Ingest implements domain.UsageStore.
func (s *Store) Ingest(ctx context.Context, b domain.Batch, at int64) (w domain.Written, err error) {
	tx, err := s.write.BeginTx(ctx, nil)
	if err != nil {
		return w, err
	}
	defer tx.Rollback() //nolint:errcheck // does nothing after Commit
	rev, err := bump(ctx, tx, "rev")
	if err != nil {
		return w, err
	}
	if w.Messages, err = ingestMessages(ctx, tx, b, rev, at); err != nil {
		return domain.Written{}, fmt.Errorf("store messages: %w", err)
	}
	insert := func(n int, query string, args func(i int) []any) (written int, err error) {
		if n == 0 {
			return 0, nil
		}
		stmt, err := tx.PrepareContext(ctx, query)
		if err != nil {
			return 0, err
		}
		defer stmt.Close() //nolint:errcheck // the transaction has the error
		for i := range n {
			res, err := stmt.ExecContext(ctx, args(i)...)
			if err != nil {
				return 0, err
			}
			rows, err := res.RowsAffected()
			if err != nil {
				return 0, err
			}
			written += int(rows)
		}
		return written, nil
	}
	w.Readings, err = insert(len(b.Readings), `INSERT INTO readings
		(provider, machine, account, at, source, window, percent, resets_at, session, rev)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`, func(i int) []any {
		r := &b.Readings[i]
		return []any{r.Provider, b.Machine, r.Account, r.At, r.Source, r.Window, r.Percent, r.ResetsAt, r.Session, rev}
	})
	if err != nil {
		return domain.Written{}, fmt.Errorf("store readings: %w", err)
	}
	w.Limits, err = insert(len(b.Limits), `INSERT INTO limits (`+limitColumns+`) VALUES (`+limitValues+`)
		ON CONFLICT DO NOTHING`, func(i int) []any { return limitArgs(&b.Limits[i], b.Machine) })
	if err != nil {
		return domain.Written{}, fmt.Errorf("store limits: %w", err)
	}
	if err := dropExpired(ctx, tx, at); err != nil {
		return domain.Written{}, err
	}
	staged, expired, err := stageLimits(ctx, tx, &b, at)
	if err != nil {
		return domain.Written{}, fmt.Errorf("store limits without proof: %w", err)
	}
	w.Limits, w.Expired = w.Limits+staged, expired
	if b.Proven {
		used := map[[2]string]bool{}
		for i := range b.Messages {
			used[[2]string{b.Messages[i].Provider, b.Messages[i].Account}] = true
		}
		for account := range used {
			if err := release(ctx, tx, account[0], account[1], b.Machine); err != nil {
				return domain.Written{}, fmt.Errorf("let limits through: %w", err)
			}
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO machines (machine, last_push) VALUES (?, ?)
		ON CONFLICT (machine) DO UPDATE SET last_push = excluded.last_push`, b.Machine, at); err != nil {
		return domain.Written{}, err
	}
	if err := tx.Commit(); err != nil {
		return domain.Written{}, err
	}
	return w, nil
}

func ingestMessages(ctx context.Context, tx *sql.Tx, b domain.Batch, rev, at int64) (written int, err error) {
	if len(b.Messages) == 0 {
		return 0, nil
	}
	insert, err := tx.PrepareContext(ctx, insertMessage)
	if err != nil {
		return 0, err
	}
	defer insert.Close() //nolint:errcheck // the transaction has the error
	correct, err := tx.PrepareContext(ctx, `UPDATE messages
		SET project = ?1, account = CASE account WHEN '' THEN ?2 ELSE account END, rev = ?3
		WHERE provider = ?4 AND id = ?5 AND machine = ?6 AND (project <> ?1 OR (account = '' AND ?2 <> ''))`)
	if err != nil {
		return 0, err
	}
	defer correct.Close() //nolint:errcheck // the transaction has the error

	var again []*domain.Message
	for i := range b.Messages {
		m := &b.Messages[i]
		res, err := insert.ExecContext(ctx, messageArgs(m, b.Machine, b.Proven, rev, at, kindOf(m))...)
		if err != nil {
			return 0, err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return 0, err
		}
		if n == 0 {
			again = append(again, m)
		}
		written += int(n)
	}
	corrected := map[string]bool{}
	for _, m := range again {
		res, err := correct.ExecContext(ctx, m.Project, m.Account, rev, m.Provider, m.ID, b.Machine)
		if err != nil {
			return 0, err
		}
		if n, err := res.RowsAffected(); err != nil {
			return 0, err
		} else if n > 0 {
			corrected[m.Provider] = true
		}
		if m.Attribution == (domain.UsageAttribution{}) {
			continue
		}
		kind := kindOf(m)
		n, err := execCount(ctx, tx, attributeMessage,
			append(attributionArgs(&m.Attribution), kind, rev, m.Provider, m.ID, b.Machine)...)
		if err != nil {
			return 0, err
		}
		if n > 0 && kind == kindCopy { // it may have counted until now
			corrected[m.Provider] = true
		}
	}
	for provider := range corrected {
		if _, err := bump(ctx, tx, sharesCounter+provider); err != nil {
			return 0, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE window_memory SET data = json_remove(data, '$.shares')
			WHERE provider = ?`, provider); err != nil {
			return 0, err
		}
	}
	return written, nil
}

// HasUsage implements domain.UsageStore.
func (s *Store) HasUsage(ctx context.Context, provider, account, machine string) (ok bool, err error) {
	err = s.read.QueryRowContext(ctx,
		"SELECT EXISTS (SELECT 1 FROM messages WHERE provider = ? AND account = ? AND machine = ? AND kind <> 'turn')",
		provider, account, machine).Scan(&ok)
	return ok, err
}

// latestLimits steps from provider to provider and from account to account
// through the primary key, however many limits each has hit.
const latestLimits = `WITH RECURSIVE providers (name) AS (
		SELECT CASE ?1 WHEN '' THEN (SELECT min(provider) FROM limits) ELSE ?1 END
		UNION ALL
		SELECT (SELECT min(provider) FROM limits WHERE provider > name) FROM providers WHERE ?1 = '' AND name IS NOT NULL
	), accounts (provider, name) AS (
		SELECT name, (SELECT min(account) FROM limits WHERE provider = providers.name) FROM providers WHERE name IS NOT NULL
		UNION ALL
		SELECT provider, (SELECT min(account) FROM limits WHERE provider = accounts.provider AND account > name)
		FROM accounts WHERE name IS NOT NULL
	)
	SELECT l.provider, l.account, l.at, l.retry_at, l.resets_at, l.session, l.model, l.code
	FROM accounts a CROSS JOIN limits l ON l.provider = a.provider AND l.account = a.name
		AND l.at = (SELECT max(at) FROM limits WHERE provider = a.provider AND account = a.name)`

// LatestLimits implements domain.UsageStore.
func (s *Store) LatestLimits(ctx context.Context, provider string) (limits []domain.Limit, err error) {
	err = each(ctx, s.read, func(rows *sql.Rows) error {
		var l domain.Limit
		err := rows.Scan(&l.Provider, &l.Account, &l.At, &l.RetryAt, &l.ResetsAt, &l.Session, &l.Model, &l.Code)
		limits = append(limits, l)
		return err
	}, latestLimits, provider)
	return limits, err
}

// Settings implements domain.UsageStore.
func (s *Store) Settings(ctx context.Context) (map[string]string, error) {
	settings := map[string]string{}
	err := each(ctx, s.read, func(rows *sql.Rows) error {
		var key, value string
		err := rows.Scan(&key, &value)
		settings[key] = value
		return err
	}, "SELECT key, value FROM settings")
	return settings, err
}

// Machines implements domain.UsageStore.
func (s *Store) Machines(ctx context.Context) (map[string]int64, error) {
	machines := map[string]int64{}
	err := each(ctx, s.read, func(rows *sql.Rows) error {
		var name string
		var at int64
		err := rows.Scan(&name, &at)
		machines[name] = at
		return err
	}, "SELECT machine, last_push FROM machines")
	return machines, err
}

// KeyNamed implements domain.KeyStore.
func (s *Store) KeyNamed(ctx context.Context, hash string) (name string, err error) {
	err = s.read.QueryRowContext(ctx, "SELECT name FROM hub_keys WHERE hash = ? AND revoked IS NULL", hash).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return name, err
}

// failedTurn is whether a message is a counted turn that didn't end well. The
// message's ID is domain.TurnMessagePrefix, the turn's source, ":" and its event.
const failedTurn = `(kind = 'turn' AND EXISTS (SELECT 1 FROM turns t WHERE t.source = messages.machine
	AND t.event_id = substr(messages.id, length('` + domain.TurnMessagePrefix + `' || messages.machine) + 2) AND t.status <> 'ok'))`

const messageColumns = `seq, provider, id, at, project, session, model, family, input, output, cw5m, cw1h, cr, account, machine, kind = 'copy', ` +
	failedTurn + `, ` + attributionColumns

func scanMessage(rows *sql.Rows) (m domain.StoredMessage, err error) {
	t, a := &m.Tokens, &m.Attribution
	err = rows.Scan(&m.Seq, &m.Provider, &m.ID, &m.At, &m.Project, &m.Session, &m.Model, &m.Family,
		&t.Input, &t.Output, &t.CacheWrite5m, &t.CacheWrite1h, &t.CacheRead, &m.Account, &m.Machine, &m.Copy, &m.Failed,
		&a.AgentID, &a.Runtime, &a.Flow.TeamID, &a.Flow.ProjectID, &a.Flow.InstanceID, &a.WorkItemID, &a.WorkerRunID, &a.TurnID)
	return m, err
}

const readingColumns = `seq, provider, machine, account, at, source, window, percent, resets_at, session`

func scanReading(rows *sql.Rows) (r domain.StoredReading, err error) {
	err = rows.Scan(&r.Seq, &r.Provider, &r.Machine, &r.Account, &r.At, &r.Source, &r.Window, &r.Percent, &r.ResetsAt, &r.Session)
	return r, err
}

func readChanges(ctx context.Context, tx *sql.Tx, messages, readings string, arg1, arg2 int64) (c domain.Changes, err error) {
	c.Shares = map[string]int64{}
	err = each(ctx, tx, func(rows *sql.Rows) error {
		var name string
		var value int64
		err := rows.Scan(&name, &value)
		if name == "rev" {
			c.Rev = value
		} else {
			c.Shares[name[len(sharesCounter):]] = value
		}
		return err
	}, "SELECT name, value FROM counters")
	if err != nil {
		return c, err
	}
	err = each(ctx, tx, func(rows *sql.Rows) error {
		m, err := scanMessage(rows)
		c.Messages = append(c.Messages, m)
		return err
	}, "SELECT "+messageColumns+" FROM messages "+messages, arg1)
	if err != nil {
		return c, err
	}
	return c, each(ctx, tx, func(rows *sql.Rows) error {
		r, err := scanReading(rows)
		c.Readings = append(c.Readings, r)
		return err
	}, "SELECT "+readingColumns+" FROM readings "+readings, arg2)
}

// Left to itself, SQLite reads the whole table in the order asked for.
const (
	messagesAfter = "INDEXED BY messages_rev WHERE rev > ? ORDER BY seq"
	readingsAfter = "INDEXED BY readings_rev WHERE rev > ? ORDER BY seq"
)

// ChangesAfter implements domain.UsageStore.
func (s *Store) ChangesAfter(ctx context.Context, rev int64) (c domain.Changes, err error) {
	// Most calls find nothing new, so they don't open a transaction.
	err = s.read.QueryRowContext(ctx, "SELECT value FROM counters WHERE name = 'rev'").Scan(&c.Rev)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	if err != nil || c.Rev == rev {
		return c, err
	}
	tx, err := s.read.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return c, err
	}
	defer tx.Rollback() //nolint:errcheck // it only reads
	return readChanges(ctx, tx, messagesAfter, readingsAfter, rev, rev)
}

// Snapshot implements domain.UsageStore.
func (s *Store) Snapshot(ctx context.Context, messagesSince, readingsSince int64) (*domain.Snapshot, error) {
	tx, err := s.reports.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback() //nolint:errcheck // it only reads
	snap := &domain.Snapshot{Memory: map[domain.WindowKey]domain.WindowMemory{}}
	snap.Changes, err = readChanges(ctx, tx, "WHERE at >= ? ORDER BY at, seq", "WHERE at >= ? ORDER BY at, seq", messagesSince, readingsSince)
	if err != nil {
		return nil, err
	}
	err = each(ctx, tx, func(rows *sql.Rows) error {
		var a domain.AccountSpan
		err := rows.Scan(&a.Provider, &a.Account, &a.First, &a.Last)
		snap.Accounts = append(snap.Accounts, a)
		return err
	}, `SELECT provider, account, IFNULL(min(CASE WHEN session IS NOT NULL THEN max(at, 1) END), 0),
			IFNULL(max(CASE WHEN NOT `+failedTurn+` THEN at END), 0)
		FROM messages WHERE account <> '' AND kind <> 'copy' GROUP BY provider, account`)
	if err != nil {
		return nil, err
	}
	for list, where := range map[*[]domain.StoredReading]string{&snap.Latest: "", &snap.Resets: " AND resets_at > 0"} {
		err = each(ctx, tx, func(rows *sql.Rows) error {
			r, err := scanReading(rows)
			*list = append(*list, r)
			return err
		}, `SELECT `+readingColumns+` FROM (SELECT *, max(at) OVER (PARTITION BY provider, account, window) AS newest
			FROM readings WHERE account <> ''`+where+`) WHERE at = newest ORDER BY seq`)
		if err != nil {
			return nil, err
		}
	}
	err = each(ctx, tx, func(rows *sql.Rows) error {
		var key domain.WindowKey
		var data string
		if err := rows.Scan(&key.Provider, &key.Account, &key.Window, &data); err != nil {
			return err
		}
		var m domain.WindowMemory
		if err := json.Unmarshal([]byte(data), &m); err != nil {
			return fmt.Errorf("window memory: %w", err)
		}
		snap.Memory[key] = m
		return nil
	}, "SELECT provider, account, window, data FROM window_memory")
	return snap, err
}

// SessionAccount implements domain.UsageStore.
func (s *Store) SessionAccount(ctx context.Context, provider string, key domain.SessionKey, at int64) (account string, after bool, err error) {
	const from = "SELECT account FROM messages WHERE account <> '' AND kind <> 'copy' AND provider = ? AND machine = ? AND session = ? AND at "
	for _, query := range []string{from + "<= ? ORDER BY at DESC, id DESC LIMIT 1", from + "> ? ORDER BY at, id LIMIT 1"} {
		err = s.read.QueryRowContext(ctx, query, provider, key.Machine, key.Session, at).Scan(&account)
		if !errors.Is(err, sql.ErrNoRows) {
			return account, after, err
		}
		after = true
	}
	return "", false, nil
}

// ProjectUsed implements domain.UsageStore.
func (s *Store) ProjectUsed(ctx context.Context, provider, project string, accounts []string) (used bool, err error) {
	for _, account := range accounts {
		err = s.read.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM messages
			WHERE provider = ? AND project = ? AND account = ? AND session IS NOT NULL AND kind <> 'copy')`, provider, project, account).Scan(&used)
		if used || err != nil {
			break
		}
	}
	return used, err
}

// EachMessage implements domain.UsageStore.
func (s *Store) EachMessage(ctx context.Context, provider string, f func(*domain.Message)) error {
	return each(ctx, s.reports, func(rows *sql.Rows) error {
		m, err := scanMessage(rows)
		if err == nil {
			f(&m.Message)
		}
		return err
	}, "SELECT "+messageColumns+" FROM messages WHERE provider = ? AND session IS NOT NULL AND kind <> 'copy' ORDER BY machine, session, at, id", provider)
}

// TokenTotals implements domain.UsageStore.
func (s *Store) TokenTotals(ctx context.Context, provider string, f func(account, project, model string, t domain.Tokens, last int64)) error {
	return each(ctx, s.reports, func(rows *sql.Rows) error {
		var account, project, model string
		var t domain.Tokens
		var last int64
		err := rows.Scan(&account, &project, &model, &t.Input, &t.Output, &t.CacheWrite5m, &t.CacheWrite1h, &t.CacheRead, &last)
		if err == nil {
			f(account, project, model, t, last)
		}
		return err
	}, `SELECT account, project, IFNULL(model, ''), sum(input), sum(output), sum(cw5m), sum(cw1h), sum(cr), max(at)
		FROM messages WHERE provider = ? AND kind <> 'copy' GROUP BY 1, 2, 3`, provider)
}

// SaveMemory implements domain.UsageStore.
func (s *Store) SaveMemory(ctx context.Context, memory map[domain.WindowKey]domain.WindowMemory, shares map[string]int64) error {
	tx, err := s.write.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // does nothing after Commit
	var stale []string
	err = each(ctx, tx, func(rows *sql.Rows) error {
		var name string
		var value int64
		err := rows.Scan(&name, &value)
		if provider := name[len(sharesCounter):]; shares[provider] != value {
			stale = append(stale, provider)
		}
		return err
	}, "SELECT name, value FROM counters WHERE name <> 'rev'")
	if err != nil {
		return err
	}
	for key, m := range memory {
		if slices.Contains(stale, key.Provider) {
			m.Shares = domain.HeldShares{} // the fit is still right
		}
		data, err := json.Marshal(m)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO window_memory (provider, account, window, data) VALUES (?, ?, ?, ?)
			ON CONFLICT DO UPDATE SET data = excluded.data`, key.Provider, key.Account, key.Window, string(data)); err != nil {
			return err
		}
	}
	return tx.Commit()
}
