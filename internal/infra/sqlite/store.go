// SPDX-License-Identifier: Apache-2.0

// Package sqlite keeps Supply Depot's state in one SQLite database in WAL mode.
package sqlite

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/pressly/goose/v3"
	_ "modernc.org/sqlite" // database/sql driver

	"github.com/Work-Fort/SupplyDepot/internal/domain"
)

//go:embed migrations/*.sql
var migrations embed.FS

const (
	maxReaders = 8
	maxReports = 2
)

// Store implements the storage ports.
//
// SQLite takes one writer at a time, so writes queue for the one connection of
// write. In WAL mode reads don't wait for it. The health check has a
// connection of its own, and so have the reads of the whole history (reports):
// however slow they are, they can't delay it or the short reads.
type Store struct {
	write   *sql.DB
	read    *sql.DB
	reports *sql.DB
	health  *sql.DB

	path string
	file os.FileInfo // the file that was opened

	adoptPolicy AdoptPolicy
}

var (
	_ domain.Pinger     = (*Store)(nil)
	_ domain.GrantStore = (*Store)(nil)
)

// AdoptPolicy turns the text of an allot-hub policy into that of one of this
// service. Its error wraps domain.ErrPolicyDocument when it can't be read.
type AdoptPolicy func(text string) (string, error)

// Open opens the database file at path, creating it if needed, and brings its
// schema up to date. A policy that allot-hub left there goes through adopt.
func Open(ctx context.Context, path string, adopt AdoptPolicy) (*Store, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("create database directory: %w", err)
	}
	// SQLite gives its sidecar files the mode of the database.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	if err := f.Close(); err != nil {
		return nil, err
	}

	s := &Store{path: path, adoptPolicy: adopt}
	if s.file, err = os.Stat(path); err != nil {
		return nil, err
	}
	if s.write, err = openPool(path, 1, "journal_mode(wal)", "synchronous(normal)", "foreign_keys(on)"); err != nil {
		return nil, err
	}
	if err := migrate(ctx, s.write); err != nil {
		return nil, errors.Join(err, s.Close())
	}
	if err := s.adoptOldPolicy(ctx); err != nil {
		return nil, errors.Join(err, s.Close())
	}
	if s.read, err = openPool(path, maxReaders, "query_only(on)"); err != nil {
		return nil, errors.Join(err, s.Close())
	}
	if s.reports, err = openPool(path, maxReports, "query_only(on)"); err != nil {
		return nil, errors.Join(err, s.Close())
	}
	if s.health, err = openPool(path, 1, "query_only(on)"); err != nil {
		return nil, errors.Join(err, s.Close())
	}
	return s, nil
}

func openPool(path string, conns int, pragmas ...string) (*sql.DB, error) {
	// busy_timeout comes first, so that it covers the other pragmas.
	q := url.Values{"_pragma": append([]string{"busy_timeout(5000)"}, pragmas...), "_txlock": {"immediate"}}
	dsn := url.URL{Scheme: "file", Path: path, RawQuery: q.Encode()}
	db, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	db.SetMaxOpenConns(conns)
	db.SetMaxIdleConns(conns)
	return db, nil
}

func migrate(ctx context.Context, db *sql.DB) error {
	files, err := fs.Sub(migrations, "migrations")
	if err != nil {
		return err
	}
	p, err := goose.NewProvider(goose.DialectSQLite3, db, files)
	if err != nil {
		return fmt.Errorf("prepare migrations: %w", err)
	}
	if _, err := p.Up(ctx); err != nil {
		return fmt.Errorf("migrate database: %w", err)
	}
	return nil
}

// Close closes every connection.
func (s *Store) Close() error {
	var errs []error
	for _, db := range []*sql.DB{s.health, s.reports, s.read, s.write} {
		if db != nil {
			errs = append(errs, db.Close())
		}
	}
	return errors.Join(errs...)
}

// Ping checks that the database file is still where it was opened, since a
// deleted one would go on answering, and reads from every table that the
// service can't work without.
func (s *Store) Ping(ctx context.Context) error {
	file, err := os.Stat(s.path)
	if err != nil {
		return err
	}
	if !os.SameFile(file, s.file) {
		return errors.New("the database file was replaced")
	}
	var found int
	return s.health.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM meta) + EXISTS (SELECT 1 FROM messages)
		+ EXISTS (SELECT 1 FROM readings) + EXISTS (SELECT 1 FROM limits) + EXISTS (SELECT 1 FROM machines)
		+ EXISTS (SELECT 1 FROM turns) + EXISTS (SELECT 1 FROM staged_limits)
		+ EXISTS (SELECT 1 FROM grants) + EXISTS (SELECT 1 FROM policy_revisions)
		+ EXISTS (SELECT 1 FROM hub_keys) + EXISTS (SELECT 1 FROM settings) + EXISTS (SELECT 1 FROM counters)`).Scan(&found)
}

// ImportBootstrapAdmins implements domain.GrantStore.
func (s *Store) ImportBootstrapAdmins(ctx context.Context, admins []domain.Principal) (bool, error) {
	if len(admins) == 0 {
		return false, nil
	}
	tx, err := s.write.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback() //nolint:errcheck // does nothing after Commit

	now := time.Now().UnixMilli()
	res, err := tx.ExecContext(ctx,
		"INSERT INTO meta (key, value) VALUES ('bootstrap_admins_imported_at', ?) ON CONFLICT DO NOTHING",
		fmt.Sprint(now))
	if err != nil {
		return false, err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return false, err
	}
	for _, p := range admins {
		if _, err := tx.ExecContext(ctx,
			"INSERT INTO grants (principal_type, principal, role, created_at) VALUES (?, ?, ?, ?) ON CONFLICT DO NOTHING",
			string(p.Type), p.Name, string(domain.RoleSuperAdmin), now); err != nil {
			return false, fmt.Errorf("grant %s to %s: %w", domain.RoleSuperAdmin, p, err)
		}
	}
	return true, tx.Commit()
}
