package store

import (
	"context"

	"github.com/pyz2190/sad/internal/domain"
)

// Revoked requires a positive tombstone. A cache miss is not a revocation.
func (s *Store) Revoked(ctx context.Context, repo string, d domain.Decision) (bool, error) {
	var revoked bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM rule_state
 WHERE repo_id=? AND rule_id=? AND revision=? AND rule_digest=? AND state='revoked')`,
		repo, d.RuleID, d.Revision, d.RuleDigest).Scan(&revoked)
	return revoked, err
}
