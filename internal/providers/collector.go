// Package providers collects whitelisted local facts from trusted Git, the
// current workspace, synced CI material and an independent verification proof.
package providers

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/pyz2190/sad/internal/domain"
	"github.com/pyz2190/sad/internal/store"
)

// FactOutcome records how one freshly collected observation affected its head.
type FactOutcome struct {
	Field  string
	Stream string
	Result store.FactApplyResult
}

// Collection is the resolved scope plus the durable facts read back after
// ingestion. Conflict heads are returned with an empty Value so a snapshot
// builder keeps them unknown.
type Collection struct {
	Scope    domain.Scope
	Facts    []domain.Fact
	Outcomes []FactOutcome
}

// Collector combines the local providers and persists their facts.
type Collector struct {
	Store     *store.Store
	Git       *GitProvider
	Workspace *WorkspaceProvider
	CI        *CIProvider
	Proof     *ProofProvider
	Now       func() time.Time
}

func (c *Collector) now() time.Time {
	if c.Now != nil {
		return c.Now().UTC()
	}
	return time.Now().UTC()
}

// Collect reads the configured local sources, persists each whitelisted fact
// with monotonic sequence/withdrawal/conflict handling, and returns the durable
// heads for runID. CI identity fields are copied into the returned Scope so
// the caller can pass it to a snapshot builder.
func (c *Collector) Collect(ctx context.Context, runID string, scope domain.Scope) (Collection, error) {
	if c == nil || c.Store == nil {
		return Collection{}, errors.New("providers: collector needs a store")
	}
	if runID == "" || scope.RepoID == "" || scope.TaskID == "" || scope.AttemptID == "" ||
		scope.BaseRevision == "" || scope.WorkingRevision == "" || scope.OperationID == "" ||
		scope.TestID == "" {
		return Collection{}, errors.New("providers: incomplete collection scope")
	}
	now := c.now()
	resolved := scope
	var facts []domain.Fact

	if c.CI != nil {
		observation, err := c.CI.Read()
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return Collection{}, err
		}
		if err == nil && observation.matches(scope) {
			resolved = observation.scopeFor(resolved)
			facts = append(facts, observation.facts(resolved)...)
		}
	}
	if c.Workspace != nil {
		observation, err := c.Workspace.Read()
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return Collection{}, err
		}
		if err == nil && observation.matches(resolved) {
			facts = append(facts, observation.facts(resolved)...)
		}
	}
	if c.Proof != nil {
		observation, err := c.Proof.Read()
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return Collection{}, err
		}
		if err == nil {
			proofFacts, err := c.Proof.factsFor(resolved, observation, c.Proof.WatchPaths)
			if err != nil {
				return Collection{}, err
			}
			facts = append(facts, proofFacts...)
		}
	}
	if c.Git != nil {
		gitFacts, err := c.Git.Collect(ctx, resolved)
		if err != nil {
			return Collection{}, err
		}
		facts = append(facts, gitFacts...)
	}

	if err := c.Store.PutRun(ctx, store.Run{
		ID: runID, Scope: resolved, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		return Collection{}, err
	}
	outcomes := make([]FactOutcome, 0, len(facts))
	for _, fact := range facts {
		result, err := c.Store.IngestFactHead(ctx, store.FactHead{
			RunID: runID, Fact: fact, UpdatedAt: now,
		})
		if err != nil {
			return Collection{}, err
		}
		outcomes = append(outcomes, FactOutcome{Field: fact.Field, Stream: fact.Stream, Result: result})
	}
	loaded, err := c.Load(ctx, runID)
	if err != nil {
		return Collection{}, err
	}
	return Collection{Scope: resolved, Facts: loaded, Outcomes: outcomes}, nil
}

// Load reads durable fact heads for a run, mapping a conflict flag to an
// empty Value so snapshot builders treat that field as unknown.
func (c *Collector) Load(ctx context.Context, runID string) ([]domain.Fact, error) {
	if c == nil || c.Store == nil {
		return nil, errors.New("providers: collector needs a store")
	}
	heads, err := c.Store.ListFactHeads(ctx, runID)
	if err != nil {
		return nil, err
	}
	facts := make([]domain.Fact, 0, len(heads))
	for _, head := range heads {
		fact := head.Fact
		if head.Conflict {
			fact.Value = ""
		}
		facts = append(facts, fact)
	}
	return facts, nil
}
