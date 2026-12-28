// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Work-Fort/SupplyDepot/internal/domain"
)

// adopt keeps a policy as it is. What a real one becomes is tested where the
// adapters are put together.
func adopt(text string) (string, error) {
	if text == "{" {
		return "", domain.ErrPolicyDocument
	}
	return text, nil
}

func open(t *testing.T, path string) *Store {
	t.Helper()
	s, err := Open(t.Context(), path, adopt)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestOpenSetsUpTheFile(t *testing.T) {
	// The name holds characters that mean something in a DSN.
	path := filepath.Join(t.TempDir(), "new dir", "a?b#c%20.db")
	s := open(t, path)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", info.Mode())
	}
	var mode string
	var timeout int
	if err := s.read.QueryRow("PRAGMA journal_mode").Scan(&mode); err != nil || mode != "wal" {
		t.Errorf("journal_mode %q, %v", mode, err)
	}
	if err := s.read.QueryRow("PRAGMA busy_timeout").Scan(&timeout); err != nil || timeout != 5000 {
		t.Errorf("busy_timeout %d, %v", timeout, err)
	}
	if _, err := s.read.Exec("DELETE FROM grants"); err == nil {
		t.Error("the read pool can write")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := open(t, path).Ping(t.Context()); err != nil {
		t.Errorf("after reopening: %v", err)
	}
}

func TestPingWaitsForNeitherReadersNorWriter(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "x.db"))
	tx, err := s.write.Begin() // immediate: holds the write lock
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback() //nolint:errcheck // test cleanup
	if _, err := tx.Exec("INSERT INTO meta VALUES ('k', 'v')"); err != nil {
		t.Fatal(err)
	}
	for range maxReaders {
		rows, err := s.read.Query("SELECT name FROM sqlite_schema")
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close() //nolint:errcheck // test cleanup
		if !rows.Next() {
			t.Fatal("no rows")
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if err := s.Ping(ctx); err != nil {
		t.Errorf("ping: %v", err)
	}
}

func TestPingFailsWithoutTheDatabase(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "x.db"))
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if s.Ping(t.Context()) == nil {
		t.Error("ping succeeded")
	}
}

func TestBootstrapAdminsAreImportedOnce(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "x.db"))
	kim := domain.Principal{Type: domain.PrincipalUser, Name: "kim"}
	node := domain.Principal{Type: domain.PrincipalMTLS, Name: "kim"}
	check := func(p domain.Principal, want bool) {
		t.Helper()
		if got, err := s.RoleHolders(t.Context(), domain.RoleSuperAdmin); err != nil || slices.Contains(got, p) != want {
			t.Errorf("%s: %v, %v; want %v", p, got, err, want)
		}
	}
	for i, step := range []struct {
		admins []domain.Principal
		want   bool
	}{
		{nil, false}, // starting without admins leaves the import open
		{[]domain.Principal{kim, kim}, true},
		{[]domain.Principal{kim, node}, false},
	} {
		if got, err := s.ImportBootstrapAdmins(t.Context(), step.admins); err != nil || got != step.want {
			t.Fatalf("import %d: %v, %v", i, got, err)
		}
	}
	check(kim, true)
	check(node, false)
	if _, err := s.write.Exec("DELETE FROM grants"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ImportBootstrapAdmins(t.Context(), []domain.Principal{kim}); err != nil {
		t.Fatal(err)
	}
	check(kim, false)
}

// TestChangesUseTheIndex guards the reads of every routing question, which
// must not grow with the history.
func TestChangesUseTheIndex(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "x.db"))
	for query, args := range map[string][]any{
		"SELECT " + messageColumns + " FROM messages " + messagesAfter: {1},
		"SELECT " + readingColumns + " FROM readings " + readingsAfter: {1},
		"SELECT account FROM messages WHERE account <> '' AND kind <> 'copy' AND provider = ? AND machine = ? AND session = ? AND at <= ? ORDER BY at DESC, id DESC LIMIT 1": {"p", "m", "s", 1},
		"SELECT 1 FROM messages WHERE provider = ? AND project = ? AND account = ? AND session IS NOT NULL AND kind <> 'copy'":                                               {"p", "x", "a"},
		"SELECT 1 FROM turns WHERE source = ? AND provider = ? AND account = ? AND received_at > ? AND finished_at > ?":                                                      {"m", "p", "a", 1, 1},
		"DELETE FROM staged_limits WHERE expires_at <= ?": {1},
	} {
		var id, parent, unused int
		var detail string
		if err := s.read.QueryRow("EXPLAIN QUERY PLAN "+query, args...).Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(detail, "SEARCH") {
			t.Errorf("%s: %s", query, detail)
		}
	}
}
