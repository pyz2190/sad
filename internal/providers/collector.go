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
	TestRun   *TestRunProvider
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
	return c.CollectWithMarkers(ctx, runID, scope, nil)
}

// CollectWithMarkers commits the builder's trusted project and sequence
// markers first in the same transaction as the run and provider observations.
func (c *Collector) CollectWithMarkers(ctx context.Context, runID string, scope domain.Scope, markers []domain.Fact) (Collection, error) {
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
	facts := append([]domain.Fact(nil), markers...)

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
	if c.TestRun != nil {
		observation, err := c.TestRun.Read()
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

	if len(markers) != 0 && resolved != scope {
		return Collection{}, errors.New("providers: changed marker scope")
	}
	results, err := c.Store.IngestFacts(ctx, store.Run{
		ID: runID, Scope: resolved, CreatedAt: now, UpdatedAt: now,
	}, facts)
	if err != nil {
		return Collection{}, err
	}
	outcomes := make([]FactOutcome, len(facts))
	for i, fact := range facts {
		outcomes[i] = FactOutcome{Field: fact.Field, Stream: fact.Stream, Result: results[i]}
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
