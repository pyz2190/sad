package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/pyz2190/sad/internal/domain"
)

// Run is a local attempt scope. Its ID is chosen by the caller; the scope is
// stored as columns so decisions and fact heads can refer to it.
type Run struct {
	ID        string
	Scope     domain.Scope
	CreatedAt time.Time
	UpdatedAt time.Time
}

const runColumns = `id, repo_id, task_id, attempt_id, base_revision, working_revision,
	failure_revision, run_id, job_id, job_attempt, operation_id, test_id, epoch, created_at, updated_at`

// PutRun inserts or updates a run. CreatedAt is preserved for an existing run.
func (s *Store) PutRun(ctx context.Context, run Run) error {
	return s.writeTx(ctx, "put_run", "run", func(tx *sql.Tx) error {
		return s.putRun(ctx, tx, run)
	})
}

func (s *Store) putRun(ctx context.Context, tx *sql.Tx, run Run) error {
	if run.ID == "" {
		return errors.New("store: run id is empty")
	}
	if run.Scope.RepoID == "" {
		return errors.New("store: run repo id is empty")
	}
	epoch, err := uint64ToInt64(run.Scope.Epoch, "run epoch")
	if err != nil {
		return err
	}
	if run.CreatedAt.IsZero() {
		run.CreatedAt = s.now()
	}
	if run.UpdatedAt.IsZero() {
		run.UpdatedAt = run.CreatedAt
	}
	_, err = tx.ExecContext(ctx, `
			INSERT INTO run (`+runColumns+`)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET
				repo_id = excluded.repo_id,
				task_id = excluded.task_id,
				attempt_id = excluded.attempt_id,
				base_revision = excluded.base_revision,
				working_revision = excluded.working_revision,
				failure_revision = excluded.failure_revision,
				run_id = excluded.run_id,
				job_id = excluded.job_id,
				job_attempt = excluded.job_attempt,
				operation_id = excluded.operation_id,
				test_id = excluded.test_id,
				epoch = excluded.epoch,
				updated_at = excluded.updated_at`,
		run.ID,
		run.Scope.RepoID,
		run.Scope.TaskID,
		run.Scope.AttemptID,
		run.Scope.BaseRevision,
		run.Scope.WorkingRevision,
		run.Scope.FailureRevision,
		run.Scope.RunID,
		run.Scope.JobID,
		run.Scope.JobAttempt,
		run.Scope.OperationID,
		run.Scope.TestID,
		epoch,
		encodeTime(run.CreatedAt),
		encodeTime(run.UpdatedAt),
	)
	return err
}

// GetRun returns one run or ErrNotFound.
func (s *Store) GetRun(ctx context.Context, id string) (Run, error) {
	var (
		run                  Run
		epoch                int64
		createdAt, updatedAt string
	)
	err := s.db.QueryRowContext(ctx, `SELECT `+runColumns+` FROM run WHERE id = ?`, id).Scan(
		&run.ID,
		&run.Scope.RepoID,
		&run.Scope.TaskID,
		&run.Scope.AttemptID,
		&run.Scope.BaseRevision,
		&run.Scope.WorkingRevision,
		&run.Scope.FailureRevision,
		&run.Scope.RunID,
		&run.Scope.JobID,
		&run.Scope.JobAttempt,
		&run.Scope.OperationID,
		&run.Scope.TestID,
		&epoch,
		&createdAt,
		&updatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return Run{}, ErrNotFound
	}
	if err != nil {
		return Run{}, fmt.Errorf("store: get run: %w", err)
	}
	run.Scope.Epoch = uint64(epoch)
	if run.CreatedAt, err = decodeTime(createdAt); err != nil {
		return Run{}, err
	}
	if run.UpdatedAt, err = decodeTime(updatedAt); err != nil {
		return Run{}, err
	}
	return run, nil
}
