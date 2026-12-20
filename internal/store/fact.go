package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/pyz2190/sad/internal/domain"
)

// FactHead is the current head for one fact stream. RunID identifies the
// scope; Fact.Scope is ignored on write and filled from the run on read.
type FactHead struct {
	RunID     string
	Fact      domain.Fact
	Conflict  bool
	UpdatedAt time.Time
}

// PutFactHead advances a fact head only when the incoming sequence is newer
// than the stored one. It reports whether the head was inserted or updated.
// Conflict resolution and expiry policy are handled by the caller.
func (s *Store) PutFactHead(ctx context.Context, head FactHead) (bool, error) {
	if head.RunID == "" || head.Fact.Field == "" || head.Fact.Stream == "" {
		return false, errors.New("store: fact head needs run, field and stream")
	}
	if head.Fact.Class == "" {
		return false, errors.New("store: fact class is empty")
	}
	sequence, err := uint64ToInt64(head.Fact.Sequence, "fact sequence")
	if err != nil {
		return false, err
	}
	if head.UpdatedAt.IsZero() {
		head.UpdatedAt = s.now()
	}

	applied := false
	err = s.writeTx(ctx, "put_fact_head", "fact_head", func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, `
			INSERT INTO fact_head (
				run_id, field, stream, class, sequence, occurred_at, received_at,
				expires_at, withdrawn, value, evidence_ref, dependency_digest,
				conflict, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(run_id, field, stream) DO UPDATE SET
				class = excluded.class,
				sequence = excluded.sequence,
				occurred_at = excluded.occurred_at,
				received_at = excluded.received_at,
				expires_at = excluded.expires_at,
				withdrawn = excluded.withdrawn,
				value = excluded.value,
				evidence_ref = excluded.evidence_ref,
				dependency_digest = excluded.dependency_digest,
				conflict = excluded.conflict,
				updated_at = excluded.updated_at
			WHERE excluded.sequence > fact_head.sequence`,
			head.RunID,
			head.Fact.Field,
			head.Fact.Stream,
			string(head.Fact.Class),
			sequence,
			encodeTime(head.Fact.OccurredAt),
			encodeTime(head.Fact.ReceivedAt),
			encodeTime(head.Fact.ExpiresAt),
			boolToInt(head.Fact.Withdrawn),
			head.Fact.Value,
			head.Fact.EvidenceRef,
			head.Fact.DependencyDigest,
			boolToInt(head.Conflict),
			encodeTime(head.UpdatedAt),
		)
		if err != nil {
			return err
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return err
		}
		applied = affected > 0
		return nil
	})
	return applied, err
}

// GetFactHead returns one fact head or ErrNotFound.
func (s *Store) GetFactHead(ctx context.Context, runID, field, stream string) (FactHead, error) {
	var (
		head                                    FactHead
		class                                   string
		sequence                                int64
		occurredAt, receivedAt, expiresAt, upTo string
		withdrawn, conflict                     int
	)
	err := s.db.QueryRowContext(ctx, `
		SELECT run_id, field, stream, class, sequence, occurred_at, received_at,
		       expires_at, withdrawn, value, evidence_ref, dependency_digest,
		       conflict, updated_at
		FROM fact_head WHERE run_id = ? AND field = ? AND stream = ?`,
		runID, field, stream).Scan(
		&head.RunID,
		&head.Fact.Field,
		&head.Fact.Stream,
		&class,
		&sequence,
		&occurredAt,
		&receivedAt,
		&expiresAt,
		&withdrawn,
		&head.Fact.Value,
		&head.Fact.EvidenceRef,
		&head.Fact.DependencyDigest,
		&conflict,
		&upTo,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return FactHead{}, ErrNotFound
	}
	if err != nil {
		return FactHead{}, fmt.Errorf("store: get fact head: %w", err)
	}
	head.Fact.Class = domain.FactClass(class)
	head.Fact.Sequence = uint64(sequence)
	head.Fact.Withdrawn = withdrawn != 0
	head.Conflict = conflict != 0
	if head.Fact.OccurredAt, err = decodeTime(occurredAt); err != nil {
		return FactHead{}, err
	}
	if head.Fact.ReceivedAt, err = decodeTime(receivedAt); err != nil {
		return FactHead{}, err
	}
	if head.Fact.ExpiresAt, err = decodeTime(expiresAt); err != nil {
		return FactHead{}, err
	}
	if head.UpdatedAt, err = decodeTime(upTo); err != nil {
		return FactHead{}, err
	}
	run, err := s.GetRun(ctx, runID)
	if err != nil {
		return FactHead{}, err
	}
	head.Fact.Scope = run.Scope
	return head, nil
}
