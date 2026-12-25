package providers

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/pyz2190/sad/internal/domain"
)

// CIObservation is one synced, trusted CI export. It is a complete observation
// of the historical failure; db.engine is never read from the current workspace.
type CIObservation struct {
	Version         int       `json:"v"`
	Repo            string    `json:"repo"`
	FailureRef      string    `json:"failure_ref"`
	FailureRevision string    `json:"failure_revision"`
	RunID           string    `json:"run"`
	JobID           string    `json:"job"`
	JobAttempt      string    `json:"job_attempt"`
	Operation       string    `json:"operation"`
	Test            string    `json:"test"`
	ErrorCode       string    `json:"error_code"`
	StackTag        string    `json:"stack_tag"`
	DBEngine        string    `json:"db_engine"`
	Sequence        uint64    `json:"sequence"`
	ObservedAt      time.Time `json:"observed_at"`
	ExpiresAt       time.Time `json:"expires_at"`
	Withdrawn       bool      `json:"withdrawn"`
}

// CIProvider reads a synced CI material file.
type CIProvider struct {
	File string
}

// Read loads and validates the CI observation.
func (p CIProvider) Read() (CIObservation, error) {
	if p.File == "" {
		return CIObservation{}, errors.New("providers: CI observation file is empty")
	}
	var observation CIObservation
	if err := readStrictFile(p.File, &observation); err != nil {
		return CIObservation{}, err
	}
	if observation.Version != 1 {
		return CIObservation{}, fmt.Errorf("providers: unsupported CI observation version %d", observation.Version)
	}
	if observation.Repo == "" || observation.FailureRef == "" || observation.FailureRevision == "" ||
		observation.RunID == "" || observation.JobID == "" || observation.JobAttempt == "" ||
		observation.Operation == "" || observation.Test == "" {
		return CIObservation{}, errors.New("providers: CI observation is missing failure identity fields")
	}
	if observation.Sequence == 0 {
		return CIObservation{}, errors.New("providers: CI observation sequence must be positive")
	}
	if observation.ObservedAt.IsZero() || observation.ExpiresAt.IsZero() ||
		!observation.ExpiresAt.After(observation.ObservedAt) {
		return CIObservation{}, errors.New("providers: CI observation has invalid timestamps")
	}
	return observation, nil
}

func (o CIObservation) matches(scope domain.Scope) bool {
	return o.Repo == scope.RepoID && o.Operation == scope.OperationID && o.Test == scope.TestID
}

func (o CIObservation) scopeFor(scope domain.Scope) domain.Scope {
	scope.FailureRevision = o.FailureRevision
	scope.RunID = o.RunID
	scope.JobID = o.JobID
	scope.JobAttempt = o.JobAttempt
	return scope
}

func (o CIObservation) facts(scope domain.Scope) []domain.Fact {
	factScope := o.scopeFor(scope)
	fields := []struct {
		field string
		value string
	}{
		{"ci.job", o.JobID},
		{"db.engine", o.DBEngine},
		{"error.code", o.ErrorCode},
		{"stack_tag", o.StackTag},
	}
	facts := make([]domain.Fact, 0, len(fields))
	for _, field := range fields {
		if !o.Withdrawn && field.value == "" {
			continue
		}
		facts = append(facts, domain.Fact{
			Scope: factScope, Class: domain.Failure, Field: field.field, Stream: "ci",
			Sequence: o.Sequence, OccurredAt: o.ObservedAt, ReceivedAt: o.ObservedAt,
			ExpiresAt: o.ExpiresAt, Withdrawn: o.Withdrawn, Value: field.value,
			EvidenceRef: o.FailureRef,
		})
	}
	return facts
}

// Collect reads the CI file and returns whitelisted Failure facts when the
// observation belongs to the same repo, operation and test as scope.
func (p CIProvider) Collect(ctx context.Context, scope domain.Scope) ([]domain.Fact, error) {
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
	if !observation.matches(scope) {
		return nil, nil
	}
	return observation.facts(scope), nil
}
