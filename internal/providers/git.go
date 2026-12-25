package providers

import (
	"context"
	"errors"

	"github.com/pyz2190/sad/internal/domain"
	"github.com/pyz2190/sad/internal/store"
)

// GitProvider emits the project fact only when the base revision is the
// locally authorized pinned commit and its trust anchor verifies.
type GitProvider struct {
	Policy *store.TrustPolicy
	Rules  *store.GitRuleStore
}

// Collect returns the project fact for the current trusted commit.
func (p GitProvider) Collect(ctx context.Context, scope domain.Scope) ([]domain.Fact, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if p.Policy == nil || p.Rules == nil || scope.RepoID == "" || scope.BaseRevision == "" {
		return nil, nil
	}
	ref, ok := p.Policy.Ref(scope.RepoID)
	if !ok || ref.Commit != scope.BaseRevision {
		return nil, nil
	}
	if err := p.Rules.VerifyEvidence(ctx, ref, nil); err != nil {
		if errors.Is(err, store.ErrUntrusted) {
			return nil, nil
		}
		return nil, err
	}
	return []domain.Fact{{
		Scope: scope, Class: domain.Project, Field: "project", Stream: "git",
		Sequence: 1, OccurredAt: ref.SyncedAt, ReceivedAt: ref.SyncedAt,
		Value: ref.RepoID, EvidenceRef: ref.Commit,
	}}, nil
}
