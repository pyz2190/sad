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

// DeliveryHeads reads only generation and deduplication data for one run.
func (s *Store) DeliveryHeads(ctx context.Context, run string, scope domain.Scope) (map[string]FactHead, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT field,sequence,value,evidence_ref FROM fact_head WHERE run_id=? AND stream='engine' AND field LIKE 'delivery/%'", run)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	heads := map[string]FactHead{}
	for rows.Next() {
		f := domain.Fact{Scope: scope, Stream: "engine"}
		if err := rows.Scan(&f.Field, &f.Sequence, &f.Value, &f.EvidenceRef); err != nil {
			return nil, err
		}
		heads[f.Field] = FactHead{RunID: run, Fact: f}
	}
	return heads, rows.Err()
}

// InsertDecision stores an immutable decision. Inserting the same ID twice is
// a constraint error rather than a silent overwrite.
func (s *Store) InsertDecision(ctx context.Context, record DecisionRecord) error {
	return s.insertDecisions(ctx, []DecisionRecord{record}, "", "", "")
}

// RecordCandidates persists a request's immutable predictions and retrieval
// audit in one WAL transaction. Delivery is recorded only after stdout succeeds.
func (s *Store) RecordCandidates(ctx context.Context, records []DecisionRecord, repo, request, commit string) error {
	if repo == "" || request == "" || commit == "" {
		return errors.New("missing prediction scope")
	}
	return s.insertDecisions(ctx, records, repo, request, commit)
}
func (s *Store) insertDecisions(ctx context.Context, records []DecisionRecord, repo, request, commit string) error {
	if len(records) == 0 {
		return nil
	}
	return s.writeTx(ctx, "insert_decision", "decision", func(tx *sql.Tx) error {
		stmt, err := tx.PrepareContext(ctx, `
			INSERT INTO decision (
				id, run_id, rule_id, rule_digest, snapshot_digest, policy_version,
				revision, mode, result, action, reason, missing_json,
				evidence_refs_json, created_at, snapshot_fields_json,request_id,code_sha
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
		if err != nil {
			return err
		}
		defer stmt.Close()
		var audit *sql.Stmt
		if repo != "" {
			audit, err = tx.PrepareContext(ctx, `INSERT INTO event(version,repo,source,event_id,decision_id,kind,occurred_at,evidence_ref,received_at)
 VALUES (1,?1,'engine','eligible-'||?2,?2,'eligible',?3,'',?3),(1,?1,'engine','retrieved-'||?2,?2,'retrieved',?3,'',?3)`)
			if err != nil {
				return err
			}
			defer audit.Close()
		}
		for _, record := range records {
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

			_, err = stmt.ExecContext(ctx, record.Decision.ID,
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
				request, commit)
			if err != nil {
				return err
			}
			if audit != nil {
				if _, err = audit.ExecContext(ctx, repo, record.Decision.ID, encodeTime(record.CreatedAt)); err != nil {
					return err
				}
			}
		}
		return nil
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
