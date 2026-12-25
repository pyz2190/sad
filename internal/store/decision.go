package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/pyz2190/sad/internal/domain"
)

// DecisionRecord is a domain decision plus the local run and time it belongs to.
type DecisionRecord struct {
	RunID          string
	Decision       domain.Decision
	CreatedAt      time.Time
	SnapshotFields map[string]domain.ResolvedFact
}

// InsertDecision stores an immutable decision. Inserting the same ID twice is
// a constraint error rather than a silent overwrite.
func (s *Store) InsertDecision(ctx context.Context, record DecisionRecord) error {
	if record.RunID == "" || record.Decision.ID == "" {
		return errors.New("store: decision needs a run id and a decision id")
	}
	revision, err := uint64ToInt64(record.Decision.Revision, "decision revision")
	if err != nil {
		return err
	}
	missing, err := encodeStrings(record.Decision.Missing)
	if err != nil {
		return err
	}
	evidenceRefs, err := encodeStrings(record.Decision.EvidenceRefs)
	if err != nil {
		return err
	}
	snapshotFields, err := encodeDecisionSnapshot(record.SnapshotFields)
	if err != nil {
		return err
	}
	if record.CreatedAt.IsZero() {
		record.CreatedAt = s.now()
	}
	return s.writeTx(ctx, "insert_decision", "decision", func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
			INSERT INTO decision (
				id, run_id, rule_id, rule_digest, snapshot_digest, policy_version,
				revision, mode, result, action, reason, missing_json,
				evidence_refs_json, created_at, snapshot_fields_json
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			record.Decision.ID,
			record.RunID,
			record.Decision.RuleID,
			record.Decision.RuleDigest,
			record.Decision.SnapshotDigest,
			record.Decision.PolicyVersion,
			revision,
			string(record.Decision.Mode),
			int(record.Decision.Result),
			string(record.Decision.Action),
			record.Decision.Reason,
			missing,
			evidenceRefs,
			encodeTime(record.CreatedAt),
			snapshotFields,
		)
		return err
	})
}

// GetDecision returns one decision or ErrNotFound.
func (s *Store) GetDecision(ctx context.Context, id string) (DecisionRecord, error) {
	var (
		record                        DecisionRecord
		revision                      int64
		mode, action                  string
		result                        int
		missingJSON, evidenceRefsJSON string
		createdAt                     string
		snapshotFieldsJSON            string
	)
	err := s.db.QueryRowContext(ctx, `
		SELECT id, run_id, rule_id, rule_digest, snapshot_digest, policy_version,
		       revision, mode, result, action, reason, missing_json,
		       evidence_refs_json, created_at, snapshot_fields_json
		FROM decision WHERE id = ?`, id).Scan(
		&record.Decision.ID,
		&record.RunID,
		&record.Decision.RuleID,
		&record.Decision.RuleDigest,
		&record.Decision.SnapshotDigest,
		&record.Decision.PolicyVersion,
		&revision,
		&mode,
		&result,
		&action,
		&record.Decision.Reason,
		&missingJSON,
		&evidenceRefsJSON,
		&createdAt,
		&snapshotFieldsJSON,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return DecisionRecord{}, ErrNotFound
	}
	if err != nil {
		return DecisionRecord{}, fmt.Errorf("store: get decision: %w", err)
	}
	record.Decision.Revision = uint64(revision)
	record.Decision.Mode = domain.Mode(mode)
	record.Decision.Result = domain.Truth(result)
	record.Decision.Action = domain.Action(action)
	if record.Decision.Missing, err = decodeStrings(missingJSON); err != nil {
		return DecisionRecord{}, err
	}
	if record.Decision.EvidenceRefs, err = decodeStrings(evidenceRefsJSON); err != nil {
		return DecisionRecord{}, err
	}
	if record.CreatedAt, err = decodeTime(createdAt); err != nil {
		return DecisionRecord{}, err
	}
	if record.SnapshotFields, err = decodeDecisionSnapshot(snapshotFieldsJSON); err != nil {
		return DecisionRecord{}, err
	}
	return record, nil
}

func encodeDecisionSnapshot(fields map[string]domain.ResolvedFact) (string, error) {
	if len(fields) == 0 {
		return "{}", nil
	}
	raw, err := json.Marshal(fields)
	if err != nil {
		return "", fmt.Errorf("store: encode decision snapshot fields: %w", err)
	}
	return string(raw), nil
}

func decodeDecisionSnapshot(raw string) (map[string]domain.ResolvedFact, error) {
	if raw == "" {
		return nil, nil
	}
	var fields map[string]domain.ResolvedFact
	if err := json.Unmarshal([]byte(raw), &fields); err != nil {
		return nil, fmt.Errorf("store: decode decision snapshot fields: %w", err)
	}
	return fields, nil
}
