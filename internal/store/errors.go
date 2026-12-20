package store

import (
	"errors"
	"fmt"
	"log/slog"
	"time"

	"modernc.org/sqlite"
)

var (
	// ErrBusy means SQLite's busy timeout expired before the write lock was
	// acquired. The write was not applied; the caller should skip this round.
	ErrBusy = errors.New("store: database busy")
	// ErrNotFound is returned when a requested record does not exist.
	ErrNotFound = errors.New("store: record not found")
	// ErrSchemaTooNew means the database was created by a newer schema.
	ErrSchemaTooNew = errors.New("store: database schema is newer than this binary")
	// ErrIndexCorrupt means the persisted rule index is internally inconsistent.
	ErrIndexCorrupt = errors.New("store: rule index is corrupt")
	// ErrUntrusted means trust information is missing or not authorized.
	ErrUntrusted = errors.New("store: trust information is missing or not authorized")
	// ErrUnsafePath means a rule references a path outside the trusted tree or
	// through a symlink, submodule or non-regular entry.
	ErrUnsafePath = errors.New("store: unsafe repository path")
	// ErrRuleFormat means a trusted rule manifest is malformed.
	ErrRuleFormat = errors.New("store: invalid rule manifest")
	// ErrRulesMissing means the trusted commit has no rules manifest.
	ErrRulesMissing = errors.New("store: trusted rules manifest is missing")
	// ErrEvidenceMissing means a proposed evidence path is not a regular file
	// in the pinned trusted commit.
	ErrEvidenceMissing = errors.New("store: evidence is missing from the trusted commit")
)

const sqliteBusy = 5

// Diagnostic describes a skipped write without exposing identifiers, values,
// paths or any other content from the caller's records.
type Diagnostic struct {
	Operation string
	Table     string
	Code      int
	Waited    time.Duration
}

// DiagnosticFunc receives one redacted diagnostic for each busy write.
type DiagnosticFunc func(Diagnostic)

// WithDiagnostics replaces the default redacted stderr diagnostic sink.
// Passing nil disables diagnostic output.
func WithDiagnostics(fn DiagnosticFunc) Option {
	return func(s *Store) { s.diagnostics = fn }
}

func defaultDiagnostic(d Diagnostic) {
	slog.Warn("store: write skipped after busy timeout",
		"operation", d.Operation,
		"table", d.Table,
		"code", d.Code,
		"waited_ms", d.Waited.Milliseconds(),
	)
}

func isSQLiteBusy(err error) bool {
	var sqliteErr *sqlite.Error
	return errors.As(err, &sqliteErr) && sqliteErr.Code()&0xff == sqliteBusy
}

func (s *Store) classifyWriteError(operation, table string, started time.Time, err error) error {
	if err == nil || !isSQLiteBusy(err) {
		return err
	}
	if s.diagnostics != nil {
		s.diagnostics(Diagnostic{
			Operation: operation,
			Table:     table,
			Code:      sqliteBusy,
			Waited:    time.Since(started),
		})
	}
	return fmt.Errorf("%w: %s", ErrBusy, operation)
}
