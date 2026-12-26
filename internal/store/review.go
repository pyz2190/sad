package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/pyz2190/sad/internal/domain"
)

type Review struct {
	Draft, Action, Before, After, Commit, At string
}

// ReviewDraft compares both digest and the row version in the same transaction
// as the audit append. Approval applies to exactly one base and revision.
func (s *Store) ReviewDraft(ctx context.Context, d Draft, action, commit string, edit *domain.Rule) error {
	return s.writeTx(ctx, "review", "draft", func(tx *sql.Tx) error {
		current, err := scanDraft(tx.QueryRowContext(ctx, "SELECT "+draftColumns+" FROM draft WHERE repo_id=? AND id=?", d.RepoID, d.ID))
		if err != nil {
			return err
		}
		if current.Status != d.Status || !current.UpdatedAt.Equal(d.UpdatedAt) || current.Rule.Digest != d.Rule.Digest {
			return errors.New("stale draft")
		}
		before := d.Rule.Digest
		switch action {
		case "edit":
			if edit == nil || edit.ID != current.Rule.ID || edit.Digest == "" {
				return errors.New("invalid edit")
			}
			current.Rule = *edit
			current.Status = DraftPendingReview
		case "approve":
			if current.Status != DraftPendingReview {
				return errors.New("only a pending draft can be approved")
			}
			current.Status = DraftApproved
		case "reject":
			if current.Status == DraftRejected {
				return errors.New("already rejected")
			}
			current.Status = DraftRejected
		case "export":
			var approved int
			err = tx.QueryRowContext(ctx, `SELECT count(*) FROM review_log WHERE id=(SELECT max(id) FROM review_log WHERE draft=? AND repo=? AND action!='export') AND action='approve' AND base_commit=? AND digest=?`, d.ID, d.RepoID, commit, before).Scan(&approved)
			if err != nil {
				return err
			}
			if current.Status != DraftApproved || approved != 1 {
				return errors.New("approval missing or stale")
			}
		default:
			return errors.New("unsupported review")
		}
		now := s.now()
		if action != "export" {
			current.UpdatedAt = now
			if err := putDraftTx(ctx, tx, &current); err != nil {
				return err
			}
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO review_log(repo,draft,action,previous_digest,digest,base_commit,at) VALUES (?,?,?,?,?,?,?)`, d.RepoID, d.ID, action, before, current.Rule.Digest, commit, encodeTime(now))
		return err
	})
}

// RevokeActive is a local emergency decision. Git publication remains a
// separate reviewed deletion. ActivateRules refuses the same tombstone.
func (s *Store) RevokeActive(ctx context.Context, ref domain.TrustedRef, id, digest string) error {
	return s.writeTx(ctx, "revoke", "rule_state", func(tx *sql.Tx) error {
		now := encodeTime(s.now())
		res, err := tx.ExecContext(ctx, `UPDATE rule_state SET state='revoked',updated_at=? WHERE repo_id=? AND rule_id=? AND rule_digest=? AND commit_sha=? AND state='active'`, now, ref.RepoID, id, digest, ref.Commit)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil || n != 1 {
			return errors.New("active revision not found")
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO review_log(repo,draft,action,previous_digest,digest,base_commit,at) VALUES (?,?,'revoke',?,'',?,?)`, ref.RepoID, id, digest, ref.Commit, now)
		return err
	})
}

func (s *Store) Reviews(ctx context.Context, repo string) ([]Review, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT draft,action,previous_digest,digest,base_commit,at FROM review_log WHERE repo=? ORDER BY id`, repo)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []Review{}
	for rows.Next() {
		var v Review
		if err := rows.Scan(&v.Draft, &v.Action, &v.Before, &v.After, &v.Commit, &v.At); err != nil {
			return nil, err
		}
		list = append(list, v)
	}
	return list, rows.Err()
}

type Trace struct {
	Request, CodeSHA, Task, Rule, Policy, Decision string
	Revision                                       uint64
	Mode                                           domain.Mode
	CreatedAt                                      time.Time
}

func (s *Store) Trace(ctx context.Context, repo, id string) (Trace, error) {
	var t Trace
	var at string
	err := s.db.QueryRowContext(ctx, `SELECT d.request_id,d.code_sha,r.task_id,d.rule_id,d.policy_version,d.id,d.revision,d.mode,d.created_at FROM decision d JOIN run r ON d.run_id=r.id WHERE d.id=? AND r.repo_id=?`, id, repo).Scan(&t.Request, &t.CodeSHA, &t.Task, &t.Rule, &t.Policy, &t.Decision, &t.Revision, &t.Mode, &at)
	if err != nil {
		return t, err
	}
	t.CreatedAt, err = decodeTime(at)
	return t, err
}
