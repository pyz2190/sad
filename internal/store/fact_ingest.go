package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/pyz2190/sad/internal/domain"
)

// FactApplyResult describes how a fact observation affected its stream head.
type FactApplyResult string

const (
	FactApplied   FactApplyResult = "applied"
	FactStale     FactApplyResult = "stale"
	FactDuplicate FactApplyResult = "duplicate"
	FactConflict  FactApplyResult = "conflict"
)

// IngestFactHead applies one observation to its field/stream head in a short
// immediate transaction. A newer sequence wins; a lower sequence is stale; a
// same-sequence observation with different content marks the head conflicted
// instead of overwriting it. A conflict is cleared only by a newer sequence.
func (s *Store) IngestFactHead(ctx context.Context, head FactHead) (FactApplyResult, error) {
	var result FactApplyResult
	err := s.writeTx(ctx, "ingest_fact_head", "fact_head", func(tx *sql.Tx) error {
		return s.applyFact(ctx, tx, head, &result)
	})
	if err != nil {
		return "", err
	}
	return result, nil
}

// IngestFacts publishes an entire observation together. A malformed field
// rolls back the batch. Each stream keeps its own sequence/conflict result.
func (s *Store) IngestFacts(ctx context.Context, run Run, facts []domain.Fact) ([]FactApplyResult, error) {
	results := make([]FactApplyResult, len(facts))
	err := s.writeTx(ctx, "ingest_facts", "fact_head", func(tx *sql.Tx) error {
		if err := s.putRun(ctx, tx, run); err != nil {
			return err
		}
		for i, f := range facts {
			if err := s.applyFact(ctx, tx, FactHead{RunID: run.ID, Fact: f, UpdatedAt: run.UpdatedAt}, &results[i]); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return results, nil
}

func (s *Store) applyFact(ctx context.Context, tx *sql.Tx, head FactHead, result *FactApplyResult) error {
	if head.RunID == "" || head.Fact.Field == "" || head.Fact.Stream == "" {
		return errors.New("store: fact head needs run, field and stream")
	}
	if head.Fact.Class == "" {
		return errors.New("store: fact class is empty")
	}
	sequence, err := uint64ToInt64(head.Fact.Sequence, "fact sequence")
	if err != nil {
		return err
	}
	if head.UpdatedAt.IsZero() {
		head.UpdatedAt = s.now()
	}
	var (
		existingClass, existingValue, existingEvidence, existingDigest string
		existingOccurred, existingReceived, existingExpires            string
		existingUpdated                                                string
		existingSequence                                               int64
		existingWithdrawn, existingConflict                            int
	)
	err = tx.QueryRowContext(ctx, `
			SELECT class, sequence, occurred_at, received_at, expires_at,
			       withdrawn, value, evidence_ref, dependency_digest,
			       conflict, updated_at
			FROM fact_head WHERE run_id = ? AND field = ? AND stream = ?`,
		head.RunID, head.Fact.Field, head.Fact.Stream).Scan(
		&existingClass, &existingSequence, &existingOccurred, &existingReceived, &existingExpires,
		&existingWithdrawn, &existingValue, &existingEvidence, &existingDigest,
		&existingConflict, &existingUpdated,
	)
	if errors.Is(err, sql.ErrNoRows) {
		_, err = tx.ExecContext(ctx, `
				INSERT INTO fact_head (
					run_id, field, stream, class, sequence, occurred_at, received_at,
					expires_at, withdrawn, value, evidence_ref, dependency_digest,
					conflict, updated_at
				) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			head.RunID, head.Fact.Field, head.Fact.Stream, string(head.Fact.Class),
			sequence, encodeTime(head.Fact.OccurredAt), encodeTime(head.Fact.ReceivedAt),
			encodeTime(head.Fact.ExpiresAt), boolToInt(head.Fact.Withdrawn),
			head.Fact.Value, head.Fact.EvidenceRef, head.Fact.DependencyDigest,
			boolToInt(head.Conflict), encodeTime(head.UpdatedAt))
		if err != nil {
			return err
		}
		*result = FactApplied
		return nil
	}
	if err != nil {
		return err
	}
	if head.Fact.Sequence > uint64(existingSequence) {
		_, err = tx.ExecContext(ctx, `
				UPDATE fact_head SET
					class = ?, sequence = ?, occurred_at = ?, received_at = ?,
					expires_at = ?, withdrawn = ?, value = ?, evidence_ref = ?,
					dependency_digest = ?, conflict = ?, updated_at = ?
				WHERE run_id = ? AND field = ? AND stream = ?`,
			string(head.Fact.Class), sequence, encodeTime(head.Fact.OccurredAt),
			encodeTime(head.Fact.ReceivedAt), encodeTime(head.Fact.ExpiresAt),
			boolToInt(head.Fact.Withdrawn), head.Fact.Value, head.Fact.EvidenceRef,
			head.Fact.DependencyDigest, boolToInt(head.Conflict), encodeTime(head.UpdatedAt),
			head.RunID, head.Fact.Field, head.Fact.Stream)
		if err != nil {
			return err
		}
		*result = FactApplied
		return nil
	}
	if head.Fact.Sequence < uint64(existingSequence) {
		*result = FactStale
		return nil
	}

	same := existingClass == string(head.Fact.Class) &&
		existingValue == head.Fact.Value &&
		existingWithdrawn == boolToInt(head.Fact.Withdrawn) &&
		existingDigest == head.Fact.DependencyDigest &&
		existingExpires == encodeTime(head.Fact.ExpiresAt) &&
		existingEvidence == head.Fact.EvidenceRef
	if !same || head.Conflict {
		if existingConflict == 0 {
			if _, err := tx.ExecContext(ctx, `
					UPDATE fact_head SET conflict = 1, updated_at = ?
					WHERE run_id = ? AND field = ? AND stream = ?`,
				encodeTime(head.UpdatedAt), head.RunID, head.Fact.Field, head.Fact.Stream); err != nil {
				return err
			}
		}
		*result = FactConflict
		return nil
	}
	if existingConflict != 0 {
		*result = FactConflict
	} else {
		*result = FactDuplicate
	}
	return nil
}

// ListFactHeads returns all field/stream heads for one run. Each Fact.Scope is
// filled from the stored run so callers can pass the facts to a snapshot
// builder without losing scope isolation.
func (s *Store) ListFactHeads(ctx context.Context, runID string) ([]FactHead, error) {
	run, err := s.GetRun(ctx, runID)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT run_id, field, stream, class, sequence, occurred_at, received_at,
		       expires_at, withdrawn, value, evidence_ref, dependency_digest,
		       conflict, updated_at
		FROM fact_head WHERE run_id = ? ORDER BY field, stream`, runID)
	if err != nil {
		return nil, fmt.Errorf("store: list fact heads: %w", err)
	}
	defer rows.Close()
	var heads []FactHead
	for rows.Next() {
		head, err := scanFactHead(rows)
		if err != nil {
			return nil, fmt.Errorf("store: scan fact head: %w", err)
		}
		head.Fact.Scope = run.Scope
		heads = append(heads, head)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list fact heads: %w", err)
	}
	return heads, nil
}

func scanFactHead(scanner interface{ Scan(...any) error }) (FactHead, error) {
	var (
		head                                    FactHead
		class                                   string
		sequence                                int64
		occurredAt, receivedAt, expiresAt, upTo string
		withdrawn, conflict                     int
	)
	err := scanner.Scan(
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
	if err != nil {
		return FactHead{}, err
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
	return head, nil
}
