// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/Work-Fort/SupplyDepot/internal/domain"
)

// The kinds of messages.
const (
	kindResponse = "response"
	kindTurn     = "turn"
	kindCopy     = "copy"
)

const (
	attributionColumns = `agent_id, runtime, flow_team_id, flow_project_id, flow_instance_id, flow_work_item_id, flow_worker_run_id, turn_id`
	attributionValues  = `?, ?, ?, ?, ?, ?, ?, ?`
	limitColumns       = `provider, account, at, machine, session, model, code, retry_at, resets_at, ` + attributionColumns
	limitValues        = `?, ?, ?, ?, ?, ?, ?, ?, ?, ` + attributionValues
)

func attributionArgs(a *domain.UsageAttribution) []any {
	return []any{a.AgentID, a.Runtime, a.Flow.TeamID, a.Flow.ProjectID, a.Flow.InstanceID, a.WorkItemID, a.WorkerRunID, a.TurnID}
}

func limitArgs(l *domain.Limit, machine string) []any {
	return append([]any{l.Provider, l.Account, l.At, machine, l.Session, l.Model, l.Code, l.RetryAt, l.ResetsAt},
		attributionArgs(&l.Attribution)...)
}

// kindOf says how a pushed response counts.
func kindOf(m *domain.Message) string {
	if domain.FeedAuthority(m.Attribution.Runtime, m.Provider) == domain.ByTurn {
		return kindCopy
	}
	return kindResponse
}

const insertMessage = `INSERT INTO messages
	(provider, id, at, project, session, model, family, input, output, cw5m, cw1h, cr, account, machine, rev, kind, known, stored_at, proven, ` +
	attributionColumns + `)
	VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ` + attributionValues + `) ON CONFLICT DO NOTHING`

func messageArgs(m *domain.Message, machine string, proven bool, rev, at int64, kind string) []any {
	return append([]any{m.Provider, m.ID, m.At, m.Project, m.Session, m.Model, m.Family,
		m.Tokens.Input, m.Tokens.Output, m.Tokens.CacheWrite5m, m.Tokens.CacheWrite1h, m.Tokens.CacheRead,
		m.Account, machine, rev, kind, m.Known, at, proven}, attributionArgs(&m.Attribution)...)
}

// attributeMessage adds what is missing of a message's attribution. When
// anything that both know differs, one of them is of another run, and so
// nothing is added. ?1 to ?8 are the attribution.
var attributeMessage = func() string {
	var set, agree, news []string
	for i, column := range strings.Split(attributionColumns, ", ") {
		set = append(set, fmt.Sprintf("%[1]s = iif(%[1]s = '', ?%[2]d, %[1]s)", column, i+1))
		agree = append(agree, fmt.Sprintf("(%[1]s = '' OR ?%[2]d = '' OR %[1]s = ?%[2]d)", column, i+1))
		news = append(news, fmt.Sprintf("(%[1]s = '' AND ?%[2]d <> '')", column, i+1))
	}
	return `UPDATE messages SET ` + strings.Join(set, ", ") + `, kind = iif(?2 = '', kind, ?9), rev = ?10
		WHERE provider = ?11 AND id = ?12 AND machine = ?13
		AND ` + strings.Join(agree, " AND ") + ` AND (` + strings.Join(news, " OR ") + `)`
}()

func execCount(ctx context.Context, tx *sql.Tx, query string, args ...any) (int, error) {
	res, err := tx.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	return int(n), err
}

// proven reports whether a machine was seen using an account: by a response, or
// by a turn that isn't too old.
func proven(ctx context.Context, tx *sql.Tx, provider, account, machine string, now int64) (ok bool, err error) {
	err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM messages
			WHERE provider = ?1 AND account = ?2 AND machine = ?3 AND kind <> 'turn')
		OR EXISTS (SELECT 1 FROM turns
			WHERE source = ?3 AND provider = ?1 AND account = ?2 AND received_at > ?4 AND finished_at > ?4)`,
		provider, account, machine, now-domain.ProofAge).Scan(&ok)
	return ok, err
}

// stageLimits stores the limits of b that nothing proved before: for good if
// something does now, else aside.
func stageLimits(ctx context.Context, tx *sql.Tx, b *domain.Batch, now int64) (written, expired int, err error) {
	for i := range b.Unproven {
		l := &b.Unproven[i]
		until := l.ProvableUntil(now)
		if until <= now {
			expired++
			continue
		}
		ok, err := proven(ctx, tx, l.Provider, l.Account, b.Machine, now)
		if err != nil {
			return 0, 0, err
		}
		n := 0
		if ok {
			n, err = execCount(ctx, tx, `INSERT INTO limits (`+limitColumns+`) VALUES (`+limitValues+`)
				ON CONFLICT DO NOTHING`, limitArgs(l, b.Machine)...)
		} else {
			// One that was let through before its proof got old stays a duplicate.
			n, err = execCount(ctx, tx, `INSERT INTO staged_limits (`+limitColumns+`, expires_at)
				SELECT ?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11, ?12, ?13, ?14, ?15, ?16, ?17, ?18
				WHERE NOT EXISTS (SELECT 1 FROM limits WHERE provider = ?1 AND account = ?2 AND at = ?3
					AND machine = ?4 AND session = ?5 AND model = ?6 AND code = ?7)
				ON CONFLICT DO NOTHING`, append(limitArgs(l, b.Machine), until)...)
		}
		if err != nil {
			return 0, 0, err
		}
		written += n
	}
	return written, expired, nil
}

func dropExpired(ctx context.Context, tx *sql.Tx, now int64) error {
	_, err := tx.ExecContext(ctx, "DELETE FROM staged_limits WHERE expires_at <= ?", now)
	return err
}

// release lets through the limits that waited for proof that machine uses an
// account. Call it after dropExpired.
func release(ctx context.Context, tx *sql.Tx, provider, account, machine string) error {
	const mine = " FROM staged_limits WHERE provider = ? AND account = ? AND machine = ?"
	for _, statement := range []string{
		"INSERT INTO limits (" + limitColumns + ") SELECT " + limitColumns + mine + " ON CONFLICT DO NOTHING",
		"DELETE" + mine,
	} {
		if _, err := tx.ExecContext(ctx, statement, provider, account, machine); err != nil {
			return err
		}
	}
	return nil
}

// RecordTurn implements domain.UsageStore.
func (s *Store) RecordTurn(ctx context.Context, t domain.Turn, at int64) (bool, error) {
	tx, err := s.write.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback() //nolint:errcheck // does nothing after Commit
	n, err := execCount(ctx, tx, `INSERT INTO turns (source, event_id, received_at, finished_at, started_at, duration_ms,
			status, provider, account, model, session, project, agent_name, harness,
			input, cached_input, output, reasoning, total, counted, `+attributionColumns+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, `+attributionValues+`) ON CONFLICT DO NOTHING`,
		append([]any{t.Source, t.EventID, at, t.FinishedAt, t.StartedAt, t.DurationMS, t.Status, t.Provider, t.Account,
			t.Model, t.Session, t.Project, t.AgentName, t.Harness, t.Tokens.Input, t.Tokens.CachedInput, t.Tokens.Output,
			t.Tokens.Reasoning, t.Tokens.Total,
			domain.FeedAuthority(t.Attribution.Runtime, t.Provider) == domain.ByTurn}, attributionArgs(&t.Attribution)...)...)
	if err != nil {
		return false, fmt.Errorf("store the turn: %w", err)
	}
	if n == 0 {
		return false, nil
	}
	if m := t.Usage(); m != nil {
		rev, err := bump(ctx, tx, "rev")
		if err != nil {
			return false, err
		}
		if _, err := tx.ExecContext(ctx, insertMessage, messageArgs(m, t.Source, true, rev, at, kindTurn)...); err != nil {
			return false, fmt.Errorf("store the turn's usage: %w", err)
		}
	}
	if err := dropExpired(ctx, tx, at); err != nil {
		return false, err
	}
	if t.Provider != "" && t.Account != "" && t.FinishedAt > at-domain.ProofAge {
		if err := release(ctx, tx, t.Provider, t.Account, t.Source); err != nil {
			return false, fmt.Errorf("let limits through: %w", err)
		}
	}
	return true, tx.Commit()
}
