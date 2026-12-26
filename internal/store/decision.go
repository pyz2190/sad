package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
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
		const insert = `
			INSERT INTO decision (
				id, run_id, rule_id, rule_digest, snapshot_digest, policy_version,
				revision, mode, result, action, reason, missing_json,
				evidence_refs_json, created_at, snapshot_fields_json, request_id, code_sha, snapshot_ref
			) VALUES `
		// Bound parameters per statement, including on older SQLite builds.
		const chunk = 50
		values := make([]any, 0, 18*min(len(records), chunk))
		audit := make([]any, 0, 2*min(len(records), chunk)+1)
		// One immutable owner per identical snapshot in this transaction.
		// Never link across requests or rely on a caller-supplied digest alone.
		type key struct{ run, digest string }
		owners := make(map[key]DecisionRecord)
		for i, record := range records {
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
			var snapshotRef sql.NullString
			var snapshotFields string
			k := key{record.RunID, record.Decision.SnapshotDigest}
			owner, known := owners[k]
			if known && reflect.DeepEqual(owner.SnapshotFields, record.SnapshotFields) {
				snapshotRef = sql.NullString{String: owner.Decision.ID, Valid: true}
			} else {
				snapshotFields, err = encodeDecisionSnapshot(record.SnapshotFields)
				if err != nil {
					return err
				}
				if k.digest != "" && len(record.SnapshotFields) > 0 {
					owners[k] = record
				}
			}
			if record.CreatedAt.IsZero() {
				record.CreatedAt = s.now()
			}

			at := encodeTime(record.CreatedAt)
			values = append(values, record.Decision.ID,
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
				at,
				snapshotFields,
				request, commit, snapshotRef)
			audit = append(audit, record.Decision.ID, at)
			if len(audit) < chunk*2 && i+1 < len(records) {
				continue
			}
			if _, err := tx.ExecContext(ctx, insert+placeholders(18, len(values)/18), values...); err != nil {
				return err
			}
			values = values[:0]
			if repo == "" {
				audit = audit[:0]
				continue
			}
			// Emit both events for every decision in the same transaction.
			rows := placeholders(2, len(audit)/2)
			_, err = tx.ExecContext(ctx, `WITH batch(id,at) AS (VALUES `+rows+`),
				kinds(kind) AS (VALUES ('eligible'),('retrieved'))
				INSERT INTO event(version,repo,source,event_id,decision_id,kind,occurred_at,evidence_ref,received_at)
				SELECT 1,?,'engine',kind||'-'||id,id,kind,at,'',at FROM batch CROSS JOIN kinds`, append(audit, repo)...)
			if err != nil {
				return err
			}
			audit = audit[:0]
		}
		return nil
	})
}

func placeholders(width, count int) string {
	row := "(" + strings.Repeat("?,", width-1) + "?)"
	return strings.Repeat(row+",", count-1) + row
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
		       evidence_refs_json, created_at,
		       CASE WHEN d.snapshot_ref IS NULL THEN d.snapshot_fields_json ELSE (
		           SELECT p.snapshot_fields_json FROM decision AS p
		           WHERE p.id=d.snapshot_ref AND p.snapshot_ref IS NULL
		             AND p.run_id=d.run_id AND p.request_id=d.request_id
		             AND p.snapshot_digest=d.snapshot_digest
		       ) END
		FROM decision AS d WHERE id = ?`, id).Scan(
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
