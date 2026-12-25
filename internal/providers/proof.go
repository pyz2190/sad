package providers

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/pyz2190/sad/internal/domain"
)

// ProofObservation is an independent retry-safety proof. The proof only
// applies when its digest matches the current operation, test and watched
// file bytes.
type ProofObservation struct {
	Version    int       `json:"v"`
	Repo       string    `json:"repo"`
	Operation  string    `json:"operation"`
	Test       string    `json:"test"`
	RetrySafe  *bool     `json:"retry_safe"`
	Digest     string    `json:"dependency_digest"`
	Sequence   uint64    `json:"sequence"`
	ObservedAt time.Time `json:"observed_at"`
	ExpiresAt  time.Time `json:"expires_at"`
	Withdrawn  bool      `json:"withdrawn"`
}

// ProofProvider reads a verification proof file. WatchPaths comes from the
// trusted rule and is never taken from the proof file.
type ProofProvider struct {
	Root       string
	File       string
	WatchPaths []string
}

func (p ProofProvider) path() string {
	if p.File != "" {
		return p.File
	}
	return filepath.Join(p.Root, ".devcontext", "proof.json")
}

// Read loads and validates the proof observation.
func (p ProofProvider) Read() (ProofObservation, error) {
	path := p.path()
	if path == "" {
		return ProofObservation{}, errors.New("providers: proof observation path is empty")
	}
	var observation ProofObservation
	if err := readStrictFile(path, &observation); err != nil {
		return ProofObservation{}, err
	}
	if observation.Version != 1 {
		return ProofObservation{}, fmt.Errorf("providers: unsupported proof observation version %d", observation.Version)
	}
	if observation.Repo == "" || observation.Operation == "" || observation.Test == "" ||
		observation.Digest == "" {
		return ProofObservation{}, errors.New("providers: proof observation is missing identity fields")
	}
	if observation.Sequence == 0 {
		return ProofObservation{}, errors.New("providers: proof observation sequence must be positive")
	}
	if observation.ObservedAt.IsZero() || observation.ExpiresAt.IsZero() ||
		!observation.ExpiresAt.After(observation.ObservedAt) {
		return ProofObservation{}, errors.New("providers: proof observation has invalid timestamps")
	}
	return observation, nil
}

func (p ProofProvider) factsFor(scope domain.Scope, observation ProofObservation, watchPaths []string) ([]domain.Fact, error) {
	if observation.Repo != scope.RepoID || observation.Operation != scope.OperationID ||
		observation.Test != scope.TestID {
		return nil, nil
	}
	base := domain.Fact{
		Scope: scope, Class: domain.Verification, Field: "retry_safe", Stream: "proof",
		Sequence: observation.Sequence, OccurredAt: observation.ObservedAt,
		ReceivedAt: observation.ObservedAt, ExpiresAt: observation.ExpiresAt,
		EvidenceRef: fmt.Sprintf("proof:%d", observation.Sequence),
	}
	if observation.Withdrawn {
		fact := base
		fact.Withdrawn = true
		fact.DependencyDigest = observation.Digest
		return []domain.Fact{fact}, nil
	}
	digest, err := DependencyDigest(p.Root, scope.OperationID, scope.TestID, watchPaths)
	if err != nil {
		// The dependency set is incomplete or unavailable. Withdraw any prior
		// proof for this sequence rather than leaving it apparently verified.
		fact := base
		fact.Withdrawn = true
		fact.DependencyDigest = observation.Digest
		return []domain.Fact{fact}, nil
	}
	if observation.RetrySafe == nil {
		return nil, nil
	}
	if observation.Digest != digest {
		fact := base
		fact.Withdrawn = true
		fact.DependencyDigest = digest
		return []domain.Fact{fact}, nil
	}
	value := "false"
	if *observation.RetrySafe {
		value = "true"
	}
	fact := base
	fact.Value = value
	fact.DependencyDigest = digest
	return []domain.Fact{fact}, nil
}

// CollectFor evaluates the proof against the given trusted watch paths.
func (p ProofProvider) CollectFor(ctx context.Context, scope domain.Scope, watchPaths []string) ([]domain.Fact, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	observation, err := p.Read()
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return p.factsFor(scope, observation, watchPaths)
}

// Collect uses the provider's configured WatchPaths.
func (p ProofProvider) Collect(ctx context.Context, scope domain.Scope) ([]domain.Fact, error) {
	return p.CollectFor(ctx, scope, p.WatchPaths)
}
