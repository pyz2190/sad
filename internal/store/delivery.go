package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/pyz2190/sad/internal/domain"
)

// RuleStatus is the activation state of one rule revision.
type RuleStatus string

const (
	RuleActive  RuleStatus = "active"
	RuleRevoked RuleStatus = "revoked"
)

// ErrRevokedRevision means an activation tried to restore a revision that was
// already revoked by a trusted sync.
var ErrRevokedRevision = errors.New("store: revoked rule revision cannot be reactivated")

// RepoState is the delivery state for one repository.
type RepoState struct {
	RepoID        string
	Paused        bool
	ActiveCommit  string
	RulesetDigest string
	SyncedAt      time.Time
	UpdatedAt     time.Time
}

// RuleState is one historical or active rule revision.
type RuleState struct {
	RepoID     string
	RuleID     string
	Revision   uint64
	RuleDigest string
	State      RuleStatus
	Commit     string
	UpdatedAt  time.Time
}

// ActivationSummary reports what one atomic activation changed.
type ActivationSummary struct {
	Active  int
	Revoked int
}

type ruleStateKey struct {
	ruleID   string
	revision uint64
	digest   string
}

// SetPaused toggles local delivery pause for one repository. Pause survives
// later rule activations and blocks rule text immediately.
func (s *Store) SetPaused(ctx context.Context, repoID string, paused bool) error {
	if repoID == "" {
		return errors.New("store: pause needs a repo id")
	}
	now := s.now()
	return s.writeTx(ctx, "set_paused", "repo_state", func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
			INSERT INTO repo_state (
				repo_id, paused, active_commit, ruleset_digest, synced_at, updated_at
			) VALUES (?, ?, '', '', ?, ?)
			ON CONFLICT(repo_id) DO UPDATE SET
				paused = excluded.paused,
				updated_at = excluded.updated_at`,
			repoID, boolToInt(paused), encodeTime(time.Time{}), encodeTime(now))
		return err
	})
}

// GetRepoState returns the current delivery state or ErrNotFound.
func (s *Store) GetRepoState(ctx context.Context, repoID string) (RepoState, error) {
	var (
		state               RepoState
		paused              int
		syncedAt, updatedAt string
	)
	err := s.db.QueryRowContext(ctx, `
		SELECT repo_id, paused, active_commit, ruleset_digest, synced_at, updated_at
		FROM repo_state WHERE repo_id = ?`, repoID).Scan(
		&state.RepoID, &paused, &state.ActiveCommit, &state.RulesetDigest, &syncedAt, &updatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return RepoState{}, ErrNotFound
	}
	if err != nil {
		return RepoState{}, fmt.Errorf("store: get repo state: %w", err)
	}
	state.Paused = paused != 0
	if state.SyncedAt, err = decodeTime(syncedAt); err != nil {
		return RepoState{}, err
	}
	if state.UpdatedAt, err = decodeTime(updatedAt); err != nil {
		return RepoState{}, err
	}
	return state, nil
}

// ActivateRules atomically switches the repo to a trusted rule set. Rules no
// longer in the set become revoked, and an already revoked revision cannot be
// reactivated. Any error rolls the whole switch back.
func (s *Store) ActivateRules(ctx context.Context, ref domain.TrustedRef, set domain.RuleSet, now time.Time) (ActivationSummary, error) {
	return s.activateRules(ctx, ref, set, now, "")
}

func (s *Store) activateRules(ctx context.Context, ref domain.TrustedRef, set domain.RuleSet, now time.Time, anchor string) (ActivationSummary, error) {
	if ref.RepoID == "" || ref.Commit == "" || ref.SyncedAt.IsZero() {
		return ActivationSummary{}, errors.New("store: activation needs repo, commit and synced_at")
	}
	if set.Ref.RepoID != ref.RepoID || set.Ref.Commit != ref.Commit {
		return ActivationSummary{}, errors.New("store: rule set ref does not match activation ref")
	}
	if set.Digest != digestRuleSet(set.Rules) {
		return ActivationSummary{}, errors.New("store: rule set digest does not match rules")
	}
	seen := make(map[string]bool, len(set.Rules))
	newKeys := make(map[ruleStateKey]struct{}, len(set.Rules))
	revisions := make([]int64, len(set.Rules))
	for i, rule := range set.Rules {
		if rule.ID == "" {
			return ActivationSummary{}, errors.New("store: activation has a rule with an empty id")
		}
		if seen[rule.ID] {
			return ActivationSummary{}, fmt.Errorf("store: activation has duplicate rule id %q", rule.ID)
		}
		seen[rule.ID] = true
		digest, err := digestRule(rule)
		if err != nil || digest != rule.Digest {
			return ActivationSummary{}, fmt.Errorf("store: rule %q digest does not match content", rule.ID)
		}
		revision, err := uint64ToInt64(rule.Revision, "rule revision")
		if err != nil {
			return ActivationSummary{}, err
		}
		revisions[i] = revision
		newKeys[ruleStateKey{rule.ID, rule.Revision, rule.Digest}] = struct{}{}
	}
	if now.IsZero() {
		now = s.now()
	}
	summary := ActivationSummary{}
	err := s.writeTx(ctx, "activate_rules", "rule_state", func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `
			SELECT rule_id, revision, rule_digest, state
			FROM rule_state WHERE repo_id = ?`, ref.RepoID)
		if err != nil {
			return err
		}
		existing := make(map[ruleStateKey]RuleStatus)
		var oldActive []ruleStateKey
		for rows.Next() {
			var (
				ruleID, digest, state string
				revision              int64
			)
			if err := rows.Scan(&ruleID, &revision, &digest, &state); err != nil {
				_ = rows.Close()
				return err
			}
			key := ruleStateKey{ruleID, uint64(revision), digest}
			existing[key] = RuleStatus(state)
			if RuleStatus(state) == RuleActive {
				oldActive = append(oldActive, key)
			}
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}

		for key := range newKeys {
			if existing[key] == RuleRevoked {
				return fmt.Errorf("%w: %s revision %d", ErrRevokedRevision, key.ruleID, key.revision)
			}
		}

		revokedCount := 0
		for _, key := range oldActive {
			if _, stillActive := newKeys[key]; stillActive {
				continue
			}
			if _, err := tx.ExecContext(ctx, `
				UPDATE rule_state SET state = 'revoked', updated_at = ?
				WHERE repo_id = ? AND rule_id = ? AND revision = ? AND rule_digest = ? AND state = 'active'`,
				encodeTime(now), ref.RepoID, key.ruleID, int64(key.revision), key.digest); err != nil {
				return err
			}
			revokedCount++
		}

		for i, rule := range set.Rules {
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO rule_state (
					repo_id, rule_id, revision, rule_digest, state, commit_sha, updated_at
				) VALUES (?, ?, ?, ?, 'active', ?, ?)
				ON CONFLICT(repo_id, rule_id, revision, rule_digest) DO UPDATE SET
					state = 'active',
					commit_sha = excluded.commit_sha,
					updated_at = excluded.updated_at`,
				ref.RepoID, rule.ID, revisions[i], rule.Digest, ref.Commit, encodeTime(now)); err != nil {
				return err
			}
		}

		if _, err := tx.ExecContext(ctx, `
			INSERT INTO repo_state (
				repo_id, paused, active_commit, ruleset_digest, synced_at, updated_at, git_anchor
			) VALUES (?, 0, ?, ?, ?, ?, ?)
			ON CONFLICT(repo_id) DO UPDATE SET
				active_commit = excluded.active_commit,
				ruleset_digest = excluded.ruleset_digest,
				git_anchor = excluded.git_anchor,
				synced_at = excluded.synced_at,
				updated_at = excluded.updated_at`,
			ref.RepoID, ref.Commit, set.Digest, encodeTime(ref.SyncedAt), encodeTime(now), anchor); err != nil {
			return err
		}
		summary = ActivationSummary{Active: len(set.Rules), Revoked: revokedCount}
		return nil
	})
	if err != nil {
		return ActivationSummary{}, err
	}
	return summary, nil
}

// GetActiveRule returns the single active revision for ruleID or ErrNotFound.
func (s *Store) GetActiveRule(ctx context.Context, repoID, ruleID string) (RuleState, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT repo_id, rule_id, revision, rule_digest, state, commit_sha, updated_at
		FROM rule_state
		WHERE repo_id = ? AND rule_id = ? AND state = 'active'`, repoID, ruleID)
	state, err := scanRuleState(row)
	if errors.Is(err, sql.ErrNoRows) {
		return RuleState{}, ErrNotFound
	}
	if err != nil {
		return RuleState{}, fmt.Errorf("store: get active rule: %w", err)
	}
	return state, nil
}

// ListRuleStates returns all known rule revisions (active and revoked).
func (s *Store) ListRuleStates(ctx context.Context, repoID string) ([]RuleState, error) {
	query := `SELECT repo_id, rule_id, revision, rule_digest, state, commit_sha, updated_at FROM rule_state`
	var args []any
	if repoID != "" {
		query += ` WHERE repo_id = ?`
		args = append(args, repoID)
	}
	query += ` ORDER BY repo_id, rule_id, revision`
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("store: list rule states: %w", err)
	}
	defer rows.Close()
	var states []RuleState
	for rows.Next() {
		state, err := scanRuleState(rows)
		if err != nil {
			return nil, fmt.Errorf("store: scan rule state: %w", err)
		}
		states = append(states, state)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list rule states: %w", err)
	}
	return states, nil
}

func scanRuleState(scanner interface{ Scan(...any) error }) (RuleState, error) {
	var (
		state                RuleState
		revision             int64
		status, updatedAtRaw string
	)
	if err := scanner.Scan(
		&state.RepoID, &state.RuleID, &revision, &state.RuleDigest,
		&status, &state.Commit, &updatedAtRaw,
	); err != nil {
		return RuleState{}, err
	}
	state.Revision = uint64(revision)
	state.State = RuleStatus(status)
	updatedAt, err := decodeTime(updatedAtRaw)
	if err != nil {
		return RuleState{}, err
	}
	state.UpdatedAt = updatedAt
	return state, nil
}
