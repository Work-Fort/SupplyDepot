// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/Work-Fort/SupplyDepot/internal/domain"
)

var _ domain.ReportStore = (*Store)(nil)

// dimensions are the columns of each dimension's key: value, account and time.
// %[1]s is the column of the record's time.
var dimensions = map[domain.UsageDimension]string{
	domain.ByFlowTeam:      "flow_team_id, '', 0",
	domain.ByFlowProject:   "flow_project_id, '', 0",
	domain.ByFlowInstance:  "flow_instance_id, '', 0",
	domain.ByFlowWorkItem:  "flow_work_item_id, '', 0",
	domain.ByFlowWorkerRun: "flow_worker_run_id, '', 0",
	domain.ByAgent:         "agent_id, '', 0",
	domain.ByRuntime:       "runtime, '', 0",
	domain.ByProvider:      "provider, '', 0",
	domain.ByAccount:       "provider, account, 0",
	domain.ByModel:         "IFNULL(model, ''), '', 0",
	domain.ByHour:          "'', '', %[1]s - %[1]s %% 3600000",
	domain.ByDay:           "'', '', %[1]s - %[1]s %% 86400000",
}

// where collects conditions and their arguments.
type where struct {
	conditions []string
	args       []any
}

func (w *where) add(condition string, args ...any) {
	w.conditions, w.args = append(w.conditions, condition), append(w.args, args...)
}

func anyOf[T ~string](column string, values []T) (string, []any) {
	if len(values) == 0 {
		return "0", nil
	}
	args := make([]any, len(values))
	for i, v := range values {
		args[i] = string(v)
	}
	return column + " IN (" + strings.TrimSuffix(strings.Repeat("?, ", len(values)), ", ") + ")", args
}

// selected are the conditions of q on a table whose records have their time in
// the column at. sent is the condition for a sender's records.
func selected(q *domain.UsageQuery, at, sent string) *where {
	w := &where{}
	w.add(at+" >= ? AND "+at+" < ?", q.Start, q.End)
	if !q.Scope.All {
		teams, args := anyOf("flow_team_id", q.Scope.Teams)
		if q.Scope.Sender != "" {
			teams, args = teams+" OR "+sent, append(args, q.Scope.Sender)
		}
		w.add("("+teams+")", args...)
	}
	a := &q.Attribution
	for _, f := range []struct{ column, value string }{
		{"flow_team_id", a.Flow.TeamID}, {"flow_project_id", a.Flow.ProjectID}, {"flow_instance_id", a.Flow.InstanceID},
		{"flow_work_item_id", a.WorkItemID}, {"flow_worker_run_id", a.WorkerRunID}, {"agent_id", a.AgentID},
		{"runtime", a.Runtime}, {"provider", q.Provider}, {"model", q.Model},
	} {
		if f.value != "" {
			w.add(f.column+" = ?", f.value)
		}
	}
	if len(q.Accounts) > 0 {
		accounts, args := anyOf("account", q.Accounts)
		w.add(accounts, args...)
	}
	return w
}

// The records that a certificate's holder sent. A push without a certificate
// can name any machine, so it isn't one of them.
const (
	sentResponses = "(proven AND machine = ?)"
	sentTurns     = "source = ?"
)

// A response's total is the sum of its parts once input and output are known.
const sumResponses = `SELECT %s, count(*), count(*), 0, 0,
	sum(input), sum(known & 1 = 0), sum(cr), sum(known & 16 = 0), sum(cw5m), sum(known & 4 = 0), sum(cw1h), sum(known & 8 = 0),
	sum(output), sum(known & 2 = 0), 0, count(*), sum(input + output + cw5m + cw1h + cr), sum(known & 3 <> 3)
	FROM messages INDEXED BY messages_at WHERE kind = 'response' AND %s GROUP BY 1, 2, 3`

// A turn's input includes the cached one, so without that what is left isn't
// known. No turn says how much was written to a cache.
const sumTurns = `SELECT %s, sum(uses), 0, count(*), sum(status = 'error'),
	IFNULL(sum(uses * max(0, input - cached_input)), 0), sum(uses AND (input IS NULL OR cached_input IS NULL)),
	IFNULL(sum(uses * cached_input), 0), sum(uses AND cached_input IS NULL), 0, sum(uses), 0, sum(uses),
	IFNULL(sum(uses * output), 0), sum(uses AND output IS NULL), IFNULL(sum(uses * reasoning), 0), sum(uses AND reasoning IS NULL),
	IFNULL(sum(uses * IFNULL(total, input + output)), 0), sum(uses AND IFNULL(total, input + output) IS NULL)
	FROM (SELECT *, counted AND (status <> 'error' OR coalesce(input, cached_input, output, reasoning, total) IS NOT NULL) AS uses
		FROM turns INDEXED BY turns_finished WHERE %s) GROUP BY 1, 2, 3`

// SumUsage implements domain.ReportStore. Copies of what turns count, and the
// messages that stand for turns, are left out.
func (s *Store) SumUsage(ctx context.Context, q domain.UsageQuery, f func(domain.UsageKey, domain.UsageSum)) error {
	tx, err := s.reports.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // it only reads
	for _, from := range []struct{ query, at, sent string }{
		{sumResponses, "at", sentResponses}, {sumTurns, "finished_at", sentTurns},
	} {
		w := selected(&q, from.at, from.sent)
		key := dimensions[q.By]
		if strings.Contains(key, "%") {
			key = fmt.Sprintf(key, from.at)
		}
		err := each(ctx, tx, func(rows *sql.Rows) error {
			var k domain.UsageKey
			var u domain.UsageSum
			err := rows.Scan(&k.Value, &k.Account, &k.Time, &u.Records, &u.ResponseCount, &u.TurnCount, &u.ErrorTurnCount,
				&u.Input.Sum, &u.Input.Missing, &u.CachedInput.Sum, &u.CachedInput.Missing,
				&u.CacheWrite5m.Sum, &u.CacheWrite5m.Missing, &u.CacheWrite1h.Sum, &u.CacheWrite1h.Missing,
				&u.Output.Sum, &u.Output.Missing, &u.Reasoning.Sum, &u.Reasoning.Missing, &u.Total.Sum, &u.Total.Missing)
			if err == nil {
				f(k, u)
			}
			return err
		}, fmt.Sprintf(from.query, key, strings.Join(w.conditions, " AND ")), w.args...)
		if err != nil {
			return err
		}
	}
	return nil
}

// LastStored implements domain.ReportStore. Each of its lookups is one step in
// an index.
func (s *Store) LastStored(ctx context.Context, scope domain.UsageScope) (last int64, err error) {
	look := func(responses, turns string, args ...any) error {
		for _, query := range []string{
			"SELECT IFNULL(max(stored_at), 0) FROM messages WHERE kind = 'response'" + responses,
			"SELECT IFNULL(max(received_at), 0) FROM turns WHERE true" + turns,
		} {
			var at int64
			if err := s.read.QueryRowContext(ctx, query, args...).Scan(&at); err != nil {
				return err
			}
			last = max(last, at)
		}
		return nil
	}
	if scope.All {
		return last, look("", "")
	}
	for _, team := range scope.Teams {
		if err := look(" AND flow_team_id = ?", " AND flow_team_id = ?", string(team)); err != nil {
			return 0, err
		}
	}
	if scope.Sender != "" {
		if err := look(" AND "+sentResponses, " AND "+sentTurns, scope.Sender); err != nil {
			return 0, err
		}
	}
	return last, nil
}
