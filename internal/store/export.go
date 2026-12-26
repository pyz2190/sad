package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// Serialize the independent source clocks with publication. A previous file
// may predate migration, or survive a process interruption before COMMIT.
func (s *Store) ExportObservation(ctx context.Context, repo, source string, previous, requested uint64, publish func(uint64) error) error {
	return s.writeTx(ctx, "collect", "export_head", func(tx *sql.Tx) error {
		var last uint64
		err := tx.QueryRowContext(ctx, "SELECT sequence FROM export_head WHERE repo=? AND stream=?", repo, source).Scan(&last)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		last = max(last, previous)
		next := requested
		if next == 0 {
			next = last + 1
		}
		if next <= last || next > 1<<53-1 {
			return fmt.Errorf("stale %s observation", source)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO export_head(repo,stream,sequence) VALUES (?,?,?) ON CONFLICT(repo,stream) DO UPDATE SET sequence=excluded.sequence`, repo, source, next); err != nil {
			return err
		}
		return publish(next)
	})
}
