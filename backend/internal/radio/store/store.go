// Package store owns the embedded SQLite database: opening, connection
// pragmas, schema migrations, and low-level integrity checks.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	_ "modernc.org/sqlite" // pure-Go SQLite driver
)

const (
	driverName = "sqlite"
	dbFileName = "radio.db"
)

// Store is a handle to the radio database.
type Store struct {
	db   *sql.DB
	read *sql.DB
	path string
}

// Open creates the data directory if needed, opens the database, applies
// pending migrations, and verifies the required connection pragmas.
func Open(ctx context.Context, dataDir string) (*Store, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(dataDir) == "" {
		return nil, errors.New("store: data directory is required")
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, fmt.Errorf("store: create data directory: %w", err)
	}
	absDir, err := filepath.Abs(dataDir)
	if err != nil {
		return nil, fmt.Errorf("store: resolve data directory: %w", err)
	}
	dbPath := filepath.Join(absDir, dbFileName)
	if err := ensureDatabaseFile(dbPath); err != nil {
		return nil, err
	}

	db, err := openDatabase(dbPath)
	if err != nil {
		return nil, err
	}
	s := &Store{db: db, path: dbPath}
	if err := s.verifyPragmas(ctx); err != nil {
		_ = s.Close()
		return nil, err
	}
	if err := s.Migrate(ctx); err != nil {
		_ = s.Close()
		return nil, err
	}
	if err := s.Check(ctx); err != nil {
		_ = s.Close()
		return nil, err
	}
	// Keep playback authentication and state reads off the writer's connection.
	readURI := url.URL{Scheme: "file", Path: dbPath, RawQuery: "mode=ro&_pragma=busy_timeout(2000)"}
	s.read, err = sql.Open(driverName, readURI.String())
	if err == nil {
		s.read.SetMaxOpenConns(4)
		s.read.SetMaxIdleConns(4)
		err = s.read.PingContext(ctx)
	}
	if err != nil {
		_ = s.Close()
		return nil, fmt.Errorf("store: open read pool: %w", err)
	}
	return s, nil
}

func ensureDatabaseFile(path string) error {
	if _, err := os.Stat(path); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("store: inspect database file: %w", err)
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		return fmt.Errorf("store: create database file: %w", err)
	}
	return file.Close()
}

func openDatabase(path string) (*sql.DB, error) {
	u := url.URL{Scheme: "file", Path: path}
	query := url.Values{}
	// These pragmas are applied by the driver to every new connection.
	query.Add("_pragma", "busy_timeout(2000)")
	query.Add("_pragma", "foreign_keys(1)")
	query.Add("_pragma", "journal_mode(WAL)")
	query.Add("_pragma", "synchronous(FULL)")
	u.RawQuery = query.Encode()

	db, err := sql.Open(driverName, u.String())
	if err != nil {
		return nil, fmt.Errorf("store: open database: %w", err)
	}
	// Keep writes and transactions serialized.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("store: ping database: %w", err)
	}
	return db, nil
}

func (s *Store) verifyPragmas(ctx context.Context) error {
	var journal string
	if err := s.db.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&journal); err != nil {
		return fmt.Errorf("store: read journal mode: %w", err)
	}
	if !strings.EqualFold(journal, "wal") {
		return fmt.Errorf("store: journal mode is %q, want wal", journal)
	}
	var foreignKeys int
	if err := s.db.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&foreignKeys); err != nil {
		return fmt.Errorf("store: read foreign_keys: %w", err)
	}
	if foreignKeys != 1 {
		return errors.New("store: foreign key enforcement is disabled")
	}
	var busyTimeout int
	if err := s.db.QueryRowContext(ctx, "PRAGMA busy_timeout").Scan(&busyTimeout); err != nil {
		return fmt.Errorf("store: read busy_timeout: %w", err)
	}
	if busyTimeout != 2000 {
		return fmt.Errorf("store: busy timeout is %d ms, want 2000", busyTimeout)
	}
	var synchronous int
	if err := s.db.QueryRowContext(ctx, "PRAGMA synchronous").Scan(&synchronous); err != nil {
		return fmt.Errorf("store: read synchronous: %w", err)
	}
	if synchronous != 2 { // 2 == FULL
		return fmt.Errorf("store: synchronous level is %d, want 2 (FULL)", synchronous)
	}
	return nil
}

// Check performs a bounded read-only readiness query.
func (s *Store) Check(ctx context.Context) error {
	if s == nil || s.db == nil {
		return errors.New("store: database is not open")
	}
	var version int
	if err := s.db.QueryRowContext(ctx, "SELECT COALESCE(MAX(version), 0) FROM schema_migrations").Scan(&version); err != nil {
		return fmt.Errorf("store: readiness query: %w", err)
	}
	if version == 0 {
		return errors.New("store: no schema migrations applied")
	}
	return nil
}

// Integrity runs SQLite's integrity and foreign-key checks. It is intended for
// tests, backup verification, and explicit operator commands rather than every
// readiness probe.
func (s *Store) Integrity(ctx context.Context) error {
	if s == nil || s.db == nil {
		return errors.New("store: database is not open")
	}
	rows, err := s.db.QueryContext(ctx, "PRAGMA integrity_check")
	if err != nil {
		return fmt.Errorf("store: integrity check: %w", err)
	}
	var problems []string
	for rows.Next() {
		var result string
		if err := rows.Scan(&result); err != nil {
			rows.Close()
			return fmt.Errorf("store: read integrity result: %w", err)
		}
		if !strings.EqualFold(result, "ok") {
			problems = append(problems, result)
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("store: integrity check: %w", err)
	}
	rows.Close()
	if len(problems) != 0 {
		return fmt.Errorf("store: integrity check failed: %s", strings.Join(problems, "; "))
	}

	rows, err = s.db.QueryContext(ctx, "PRAGMA foreign_key_check")
	if err != nil {
		return fmt.Errorf("store: foreign key check: %w", err)
	}
	defer rows.Close()
	if rows.Next() {
		var table, parent string
		var rowID, constraint sql.NullInt64
		if err := rows.Scan(&table, &rowID, &parent, &constraint); err != nil {
			return fmt.Errorf("store: read foreign key result: %w", err)
		}
		return fmt.Errorf("store: foreign key violation in table %q referencing %q", table, parent)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("store: foreign key check: %w", err)
	}
	return nil
}

// SQL exposes the underlying handle for repository methods and diagnostics.
// Callers must not change connection pragmas.
func (s *Store) SQL() *sql.DB {
	if s == nil {
		return nil
	}
	return s.db
}

// Path returns the absolute database file path.
func (s *Store) Path() string {
	if s == nil {
		return ""
	}
	return s.path
}

// Close releases the database handle.
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	if s.read == nil {
		return s.db.Close()
	}
	return errors.Join(s.read.Close(), s.db.Close())
}
