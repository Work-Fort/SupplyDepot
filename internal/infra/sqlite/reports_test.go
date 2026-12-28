// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pressly/goose/v3"

	"github.com/Work-Fort/SupplyDepot/internal/domain"
)

// TestReportsOfOldRows goes back to the schema before reports, and forward
// again with rows from then.
func TestReportsOfOldRows(t *testing.T) {
	ctx := context.Background()
	s := open(t, filepath.Join(t.TempDir(), "x.db"))
	files, err := fs.Sub(migrations, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	p, err := goose.NewProvider(goose.DialectSQLite3, s.write, files)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.DownTo(ctx, 4); err != nil {
		t.Fatal(err)
	}
	for _, row := range []string{"('claude', '1', 5, 'p', 1, 2, 0, 0, 0, 1)", "('openai-chatgpt', '2', 5, 'p', 1, 2, 0, 0, 3, 1)"} {
		if _, err := s.write.Exec("INSERT INTO messages (provider, id, at, project, input, output, cw5m, cw1h, cr, rev) VALUES " + row); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.write.Exec(`INSERT INTO turns SELECT 1, 's', 'e', 0, 5, 0, NULL, 'ok', 'claude', 'a', '', '', '', '', '',
		10, 4, 2, 1, 12, '', 'adjutant-native', '', '', '', '', '', ''`); err != nil {
		t.Fatal(err)
	}
	// agy was counted from turns on adjutant-native.
	if _, err := s.write.Exec(`INSERT INTO messages (provider, id, at, project, input, output, cw5m, cw1h, cr, rev, kind)
		VALUES ('agy', '3', 5, 'p', 1, 2, 0, 0, 0, 1, 'copy'), ('agy', 'turn.finished:s:f', 5, 'p', 1, 2, 0, 0, 0, 1, 'turn')`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.write.Exec(`INSERT INTO turns SELECT 2, 's', 'f', 0, 5, 0, NULL, 'ok', 'agy', 'a', '', '', '', '', '',
		1, 0, 2, 0, 3, '', 'adjutant-native', '', '', '', '', '', ''`); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Up(ctx); err != nil {
		t.Fatal(err)
	}
	var kinds string
	if err := s.write.QueryRow("SELECT group_concat(id || ' ' || kind) FROM messages WHERE provider = 'agy'").Scan(&kinds); err != nil || kinds != "3 response" {
		t.Errorf("agy: %q %v", kinds, err)
	}
	got := map[string]domain.UsageSum{}
	err = s.SumUsage(ctx, domain.UsageQuery{Scope: domain.UsageScope{All: true}, End: 10, By: domain.ByProvider},
		func(k domain.UsageKey, u domain.UsageSum) {
			sum := got[k.Value]
			sum.Add(u)
			got[k.Value] = sum
		})
	if err != nil {
		t.Fatal(err)
	}
	claude, openai := got["claude"], got["openai-chatgpt"]
	if claude.Records != 2 || claude.Input.Sum != 7 || claude.Total.Sum != 15 || claude.CacheWrite5m.Missing != 1 {
		t.Errorf("claude: %+v", claude)
	}
	if agy := got["agy"]; agy.Total.Sum != 3 || agy.ResponseCount != 1 || agy.TurnCount != 1 {
		t.Errorf("agy: %+v", agy)
	}
	if openai.CacheWrite5m.Missing != 1 || openai.CachedInput != (domain.UsageMetric{Sum: 3}) || openai.Total.Sum != 6 {
		t.Errorf("openai-chatgpt: %+v", openai)
	}
	if last, err := s.LastStored(ctx, domain.UsageScope{All: true}); last != 0 || err != nil {
		t.Errorf("stored at %d: %v", last, err)
	}
}

// TestLastStoredUsesIndexes checks that freshness never reads a whole table.
func TestLastStoredUsesIndexes(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "x.db"))
	for query, index := range map[string]string{
		"SELECT max(stored_at) FROM messages WHERE kind = 'response'":                                "messages_stored",
		"SELECT max(stored_at) FROM messages WHERE kind = 'response' AND flow_team_id = 'a'":         "messages_team_stored",
		"SELECT max(stored_at) FROM messages WHERE kind = 'response' AND (proven AND machine = 'a')": "messages_machine_stored",
		"SELECT max(received_at) FROM turns WHERE true":                                              "turns_stored",
		"SELECT max(received_at) FROM turns WHERE true AND flow_team_id = 'a'":                       "turns_team_stored",
		"SELECT max(received_at) FROM turns WHERE true AND source = 'a'":                             "turns_source_stored",
	} {
		var id, parent, unused int
		var plan string
		if err := s.read.QueryRow("EXPLAIN QUERY PLAN "+query).Scan(&id, &parent, &unused, &plan); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(plan, "SEARCH") || !strings.HasSuffix(plan, index) && !strings.Contains(plan, index+" ") {
			t.Errorf("%s: %s", query, plan)
		}
	}
}
