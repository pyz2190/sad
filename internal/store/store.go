package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"time"
)

// BusyTimeout is the per-connection SQLite busy timeout required by the
// project. The DSN applies it to every connection opened by database/sql.
const BusyTimeout = 50 * time.Millisecond

const busyTimeoutMS = 50

// Option configures a Store.
type Option func(*Store)

// Store is a handle to one SQLite database file.
type Store struct {
	db          *sql.DB
	diagnostics DiagnosticFunc
	now         func() time.Time
}

// Open opens path with WAL and a 50 ms busy timeout on every connection.
// It does not create the schema; call Migrate before using the tables.
func Open(ctx context.Context, path string, opts ...Option) (*Store, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("store: empty database path")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("store: resolve database path: %w", err)
	}

	query := url.Values{}
	query.Add("_pragma", fmt.Sprintf("busy_timeout(%d)", busyTimeoutMS))
	query.Add("_pragma", "foreign_keys(1)")
	query.Add("_pragma", "journal_mode(WAL)")
	query.Set("_txlock", "immediate")
	dsn := abs + "?" + query.Encode()

	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("store: open: %w", err)
	}
	s := &Store{
		db:          db,
		diagnostics: defaultDiagnostic,
		now:         func() time.Time { return time.Now().UTC() },
	}
	for _, opt := range opts {
		opt(s)
	}

	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("store: ping: %w", err)
	}
	var mode string
	if err := db.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&mode); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("store: read journal_mode: %w", err)
	}
	if !strings.EqualFold(mode, "wal") {
		_ = db.Close()
		return nil, fmt.Errorf("store: journal_mode is %q, want wal", mode)
	}
	var timeout int
	if err := db.QueryRowContext(ctx, "PRAGMA busy_timeout").Scan(&timeout); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("store: read busy_timeout: %w", err)
	}
	if timeout != busyTimeoutMS {
		_ = db.Close()
		return nil, fmt.Errorf("store: busy_timeout is %d ms, want %d", timeout, busyTimeoutMS)
	}
	return s, nil
}

// Close releases the database handle.
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

// writeTx runs fn in an immediate transaction and converts SQLite busy errors
// into ErrBusy with one redacted diagnostic. Any error rolls the transaction
// back, so a skipped write cannot leave a partial row behind.
func (s *Store) writeTx(ctx context.Context, operation, table string, fn func(*sql.Tx) error) error {
	started := time.Now()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return s.classifyWriteError(operation, table, started, err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := fn(tx); err != nil {
		return s.classifyWriteError(operation, table, started, err)
	}
	if err := tx.Commit(); err != nil {
		return s.classifyWriteError(operation, table, started, err)
	}
	return nil
}
