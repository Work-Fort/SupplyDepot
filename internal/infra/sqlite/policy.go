// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"time"

	"github.com/Work-Fort/SupplyDepot/internal/domain"
)

var (
	_ domain.PolicyStore    = (*Store)(nil)
	_ domain.DirectoryCache = (*Store)(nil)
)

// RoleHolders implements domain.GrantStore.
func (s *Store) RoleHolders(ctx context.Context, role domain.Role) ([]domain.Principal, error) {
	var holders []domain.Principal
	err := each(ctx, s.read, func(rows *sql.Rows) error {
		var p domain.Principal
		err := rows.Scan(&p.Type, &p.Name)
		holders = append(holders, p)
		return err
	}, "SELECT principal_type, principal FROM grants WHERE role = ? ORDER BY principal_type, principal", string(role))
	return holders, err
}

// PolicyHead implements domain.PolicyStore.
func (s *Store) PolicyHead(ctx context.Context) (int64, error) { return policyHead(ctx, s.read) }

func policyHead(ctx context.Context, q querier) (head int64, err error) {
	err = q.QueryRowContext(ctx, "SELECT IFNULL(MAX(revision), 0) FROM policy_revisions").Scan(&head)
	return head, err
}

const revisionColumns = "revision, sha256, created_by, note, created_at, IFNULL(rolled_back_from, 0)"

func scanRevision(scan func(...any) error, more ...any) (r domain.PolicyRevision, err error) {
	var at int64
	err = scan(append([]any{&r.Revision, &r.SHA256, &r.By, &r.Note, &at, &r.RolledBackFrom}, more...)...)
	r.At = time.UnixMilli(at)
	return r, err
}

// PolicyRevision implements domain.PolicyStore.
func (s *Store) PolicyRevision(ctx context.Context, revision int64) (*domain.PolicyRevision, error) {
	var text string
	r, err := scanRevision(s.read.QueryRowContext(ctx,
		"SELECT "+revisionColumns+", document FROM policy_revisions WHERE revision = ?", revision).Scan, &text)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	r.Text = text
	return &r, err
}

// PolicyRevisions implements domain.PolicyStore.
func (s *Store) PolicyRevisions(ctx context.Context, before int64, limit int) ([]domain.PolicyRevision, error) {
	if before == 0 {
		before = math.MaxInt64
	}
	var out []domain.PolicyRevision
	err := each(ctx, s.read, func(rows *sql.Rows) error {
		r, err := scanRevision(rows.Scan)
		out = append(out, r)
		return err
	}, "SELECT "+revisionColumns+" FROM policy_revisions WHERE revision < ? ORDER BY revision DESC LIMIT ?", before, limit)
	return out, err
}

// SavePolicy implements domain.PolicyStore.
func (s *Store) SavePolicy(ctx context.Context, base int64, r domain.PolicyRevision) (*domain.PolicyRevision, error) {
	tx, err := s.write.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback() //nolint:errcheck // does nothing after Commit
	head, err := policyHead(ctx, tx)
	if err != nil {
		return nil, err
	}
	if head != base {
		return nil, domain.ErrPolicyMoved
	}
	if err := insertPolicy(ctx, tx, &r); err != nil {
		return nil, err
	}
	return &r, tx.Commit()
}

func insertPolicy(ctx context.Context, tx *sql.Tx, r *domain.PolicyRevision) error {
	sum := sha256.Sum256([]byte(r.Text))
	r.SHA256, r.At = hex.EncodeToString(sum[:]), time.UnixMilli(time.Now().UnixMilli())
	from := sql.NullInt64{Int64: r.RolledBackFrom, Valid: r.RolledBackFrom != 0}
	return tx.QueryRowContext(ctx, `INSERT INTO policy_revisions (sha256, document, created_by, note, created_at, rolled_back_from)
		VALUES (?, ?, ?, ?, ?, ?) RETURNING revision`, r.SHA256, r.Text, r.By, r.Note, r.At.UnixMilli(), from).Scan(&r.Revision)
}

// adoptHubPolicy makes the policy that allot-hub kept as a setting the first
// revision.
func (s *Store) adoptHubPolicy(ctx context.Context, tx *sql.Tx) error {
	var text string
	err := tx.QueryRowContext(ctx, "SELECT value FROM main.settings WHERE key = ?", domain.SettingPolicy).Scan(&text)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if head, err := policyHead(ctx, tx); err != nil || head != 0 {
		return err
	}
	if text, err = s.adoptPolicy(text); err != nil {
		return err
	}
	if err := insertPolicy(ctx, tx, &domain.PolicyRevision{Text: text, By: "supply-depot", Note: "Imported from allot-hub"}); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "DELETE FROM main.settings WHERE key = ?", domain.SettingPolicy)
	return err
}

// adoptOldPolicy does that for a database that an earlier version imported. A
// policy that can't be read allowed nothing, and goes on doing so.
func (s *Store) adoptOldPolicy(ctx context.Context) error {
	tx, err := s.write.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // does nothing after Commit
	err = s.adoptHubPolicy(ctx, tx)
	if errors.Is(err, domain.ErrPolicyDocument) {
		slog.Warn("the policy imported from allot-hub can't be read and allows nothing", "err", err)
		return nil
	}
	if err != nil {
		return fmt.Errorf("adopt the policy of allot-hub: %w", err)
	}
	return tx.Commit()
}

// SaveDirectory implements domain.DirectoryCache.
func (s *Store) SaveDirectory(ctx context.Context, source string, d *domain.Directory, at time.Time) error {
	if d == nil {
		_, err := s.write.ExecContext(ctx, "UPDATE hive_directory SET checked_at = ? WHERE source = ?", at.UnixMilli(), source)
		return err
	}
	data, err := json.Marshal(d)
	if err != nil {
		return err
	}
	_, err = s.write.ExecContext(ctx, "INSERT OR REPLACE INTO hive_directory (id, source, checked_at, data) VALUES (1, ?, ?, ?)",
		source, at.UnixMilli(), string(data))
	return err
}

// LoadDirectory implements domain.DirectoryCache.
func (s *Store) LoadDirectory(ctx context.Context, source string) (*domain.Directory, time.Time, error) {
	var data string
	var at int64
	err := s.read.QueryRowContext(ctx, "SELECT data, checked_at FROM hive_directory WHERE source = ?", source).Scan(&data, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, time.Time{}, nil
	}
	if err != nil {
		return nil, time.Time{}, err
	}
	d := &domain.Directory{}
	if err := json.Unmarshal([]byte(data), d); err != nil {
		return nil, time.Time{}, err
	}
	return d, time.UnixMilli(at), d.Check()
}
