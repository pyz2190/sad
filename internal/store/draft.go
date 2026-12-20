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

// DraftStatus is the review state of an editable rule draft.
type DraftStatus string

const (
	DraftPendingReview DraftStatus = "pending_review"
	DraftApproved      DraftStatus = "approved"
	DraftRejected      DraftStatus = "rejected"
)

// Draft is an editable, unreviewed rule proposal. It is stored outside the
// trusted rule index and is never loaded by GitRuleStore.
type Draft struct {
	ID          string
	RepoID      string
	Fingerprint string
	Project     string
	Failure     string
	Operation   string
	Summary     string
	Rule        domain.Rule
	SourceKind  string
	SourceRef   string
	Status      DraftStatus
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// ProposalGateRecord is a redacted audit row for one Value Gate decision.
// It stores the fingerprint and outcome, not the proposal text.
type ProposalGateRecord struct {
	ID          int64
	RepoID      string
	Fingerprint string
	Outcome     string
	Reason      string
	DuplicateOf string
	DraftID     string
	CreatedAt   time.Time
}

func validateDraft(draft *Draft) error {
	if draft.ID == "" || draft.RepoID == "" || draft.Fingerprint == "" {
		return errors.New("store: draft needs id, repo id and fingerprint")
	}
	if draft.Rule.ID == "" {
		return errors.New("store: draft needs a rule id")
	}
	if draft.Status == "" {
		draft.Status = DraftPendingReview
	}
	switch draft.Status {
	case DraftPendingReview, DraftApproved, DraftRejected:
	default:
		return fmt.Errorf("store: unknown draft status %q", draft.Status)
	}
	return nil
}

func putDraftTx(ctx context.Context, tx *sql.Tx, draft *Draft) error {
	if err := validateDraft(draft); err != nil {
		return err
	}
	if draft.CreatedAt.IsZero() {
		draft.CreatedAt = time.Now().UTC()
	}
	if draft.UpdatedAt.IsZero() {
		draft.UpdatedAt = draft.CreatedAt
	}
	ruleJSON, err := json.Marshal(draft.Rule)
	if err != nil {
		return fmt.Errorf("store: encode draft rule: %w", err)
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO draft (
			id, repo_id, fingerprint, project, failure, operation, summary,
			rule_json, source_kind, source_ref, status, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			repo_id = excluded.repo_id,
			fingerprint = excluded.fingerprint,
			project = excluded.project,
			failure = excluded.failure,
			operation = excluded.operation,
			summary = excluded.summary,
			rule_json = excluded.rule_json,
			source_kind = excluded.source_kind,
			source_ref = excluded.source_ref,
			status = excluded.status,
			updated_at = excluded.updated_at`,
		draft.ID,
		draft.RepoID,
		draft.Fingerprint,
		draft.Project,
		draft.Failure,
		draft.Operation,
		draft.Summary,
		string(ruleJSON),
		draft.SourceKind,
		draft.SourceRef,
		string(draft.Status),
		encodeTime(draft.CreatedAt),
		encodeTime(draft.UpdatedAt),
	)
	return err
}

// PutDraft inserts or updates an editable draft. Existing CreatedAt is kept.
func (s *Store) PutDraft(ctx context.Context, draft Draft) error {
	return s.writeTx(ctx, "put_draft", "draft", func(tx *sql.Tx) error {
		return putDraftTx(ctx, tx, &draft)
	})
}

const draftColumns = `id, repo_id, fingerprint, project, failure, operation, summary,
	rule_json, source_kind, source_ref, status, created_at, updated_at`

func scanDraft(scanner interface{ Scan(...any) error }) (Draft, error) {
	var (
		draft                Draft
		ruleJSON, status     string
		createdAt, updatedAt string
	)
	err := scanner.Scan(
		&draft.ID,
		&draft.RepoID,
		&draft.Fingerprint,
		&draft.Project,
		&draft.Failure,
		&draft.Operation,
		&draft.Summary,
		&ruleJSON,
		&draft.SourceKind,
		&draft.SourceRef,
		&status,
		&createdAt,
		&updatedAt,
	)
	if err != nil {
		return Draft{}, err
	}
	if err := json.Unmarshal([]byte(ruleJSON), &draft.Rule); err != nil {
		return Draft{}, fmt.Errorf("store: decode draft rule: %w", err)
	}
	draft.Status = DraftStatus(status)
	if draft.CreatedAt, err = decodeTime(createdAt); err != nil {
		return Draft{}, err
	}
	if draft.UpdatedAt, err = decodeTime(updatedAt); err != nil {
		return Draft{}, err
	}
	return draft, nil
}

// GetDraft returns one draft or ErrNotFound.
func (s *Store) GetDraft(ctx context.Context, id string) (Draft, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+draftColumns+` FROM draft WHERE id = ?`, id)
	draft, err := scanDraft(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Draft{}, ErrNotFound
	}
	if err != nil {
		return Draft{}, fmt.Errorf("store: get draft: %w", err)
	}
	return draft, nil
}

// FindDraftByFingerprint returns the first pending or approved draft with the
// same repo and dedupe fingerprint.
func (s *Store) FindDraftByFingerprint(ctx context.Context, repoID, fingerprint string) (Draft, bool, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+draftColumns+`
		FROM draft
		WHERE repo_id = ? AND fingerprint = ? AND status IN ('pending_review', 'approved')
		ORDER BY created_at, id LIMIT 1`, repoID, fingerprint)
	draft, err := scanDraft(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Draft{}, false, nil
	}
	if err != nil {
		return Draft{}, false, fmt.Errorf("store: find draft by fingerprint: %w", err)
	}
	return draft, true, nil
}

// ListDrafts returns drafts in creation order. An empty repoID lists all repos.
func (s *Store) ListDrafts(ctx context.Context, repoID string) ([]Draft, error) {
	query := `SELECT ` + draftColumns + ` FROM draft`
	var args []any
	if repoID != "" {
		query += ` WHERE repo_id = ?`
		args = append(args, repoID)
	}
	query += ` ORDER BY created_at, id`
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("store: list drafts: %w", err)
	}
	defer rows.Close()
	var drafts []Draft
	for rows.Next() {
		draft, err := scanDraft(rows)
		if err != nil {
			return nil, fmt.Errorf("store: scan draft: %w", err)
		}
		drafts = append(drafts, draft)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list drafts: %w", err)
	}
	return drafts, nil
}

// RecordProposal writes one redacted gate outcome and, for a qualified
// proposal, its separate draft, in one transaction.
func (s *Store) RecordProposal(ctx context.Context, record ProposalGateRecord, draft *Draft) error {
	if record.RepoID == "" || record.Fingerprint == "" || record.Outcome == "" || record.Reason == "" {
		return errors.New("store: proposal gate record needs repo, fingerprint, outcome and reason")
	}
	if record.CreatedAt.IsZero() {
		record.CreatedAt = s.now()
	}
	return s.writeTx(ctx, "record_proposal", "proposal_gate", func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO proposal_gate (
				repo_id, fingerprint, outcome, reason, duplicate_of, draft_id, created_at
			) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			record.RepoID,
			record.Fingerprint,
			record.Outcome,
			record.Reason,
			record.DuplicateOf,
			record.DraftID,
			encodeTime(record.CreatedAt),
		); err != nil {
			return err
		}
		if draft != nil {
			if err := putDraftTx(ctx, tx, draft); err != nil {
				return err
			}
		}
		return nil
	})
}

// ListProposalGate returns gate audit rows for repoID in insertion order.
// An empty repoID lists all repos.
func (s *Store) ListProposalGate(ctx context.Context, repoID string) ([]ProposalGateRecord, error) {
	query := `SELECT id, repo_id, fingerprint, outcome, reason, duplicate_of, draft_id, created_at
		FROM proposal_gate`
	var args []any
	if repoID != "" {
		query += ` WHERE repo_id = ?`
		args = append(args, repoID)
	}
	query += ` ORDER BY id`
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("store: list proposal gate: %w", err)
	}
	defer rows.Close()
	var records []ProposalGateRecord
	for rows.Next() {
		var (
			record    ProposalGateRecord
			createdAt string
		)
		if err := rows.Scan(
			&record.ID,
			&record.RepoID,
			&record.Fingerprint,
			&record.Outcome,
			&record.Reason,
			&record.DuplicateOf,
			&record.DraftID,
			&createdAt,
		); err != nil {
			return nil, fmt.Errorf("store: scan proposal gate: %w", err)
		}
		if record.CreatedAt, err = decodeTime(createdAt); err != nil {
			return nil, err
		}
		records = append(records, record)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list proposal gate: %w", err)
	}
	return records, nil
}
