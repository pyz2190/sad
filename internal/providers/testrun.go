package providers

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/pyz2190/sad/internal/domain"
)

// TestRunObservation is a trusted local test execution observation produced
// outside agent authority. It supplies local test failure facts without
// fabricating remote CI identity (ci.job / db.engine remain unknown unless
// supplied by an independent CI observation).
type TestRunObservation struct {
	Version         int       `json:"v"`
	Repo            string    `json:"repo"`
	FailureRef      string    `json:"failure_ref"`
	FailureRevision string    `json:"failure_revision"`
	Operation       string    `json:"operation"`
	Test            string    `json:"test"`
	Framework       string    `json:"framework"`
	TestNode        string    `json:"test_node,omitempty"`
	ErrorType       string    `json:"error_type,omitempty"`
	ErrorCode       string    `json:"error_code,omitempty"`
	ErrorSignature  string    `json:"error_signature,omitempty"`
	StackTag        string    `json:"stack_tag,omitempty"`
	TracebackPaths  []string  `json:"traceback_paths,omitempty"`
	Sequence        uint64    `json:"sequence"`
	ObservedAt      time.Time `json:"observed_at"`
	ExpiresAt       time.Time `json:"expires_at"`
	Withdrawn       bool      `json:"withdrawn"`
}

// TestRunProvider reads a trusted local test execution observation file.
type TestRunProvider struct {
	Root string
	File string
}

// Read loads and validates the local test execution observation.
func (p TestRunProvider) Read() (TestRunObservation, error) {
	if p.Root != "" {
		if err := externalFile(p.Root, p.File); err != nil {
			return TestRunObservation{}, err
		}
	}
	if p.File == "" {
		return TestRunObservation{}, errors.New("providers: testrun observation file is empty")
	}
	var observation TestRunObservation
	if err := readStrictFile(p.File, &observation); err != nil {
		return TestRunObservation{}, err
	}
	if observation.Version != 1 {
		return TestRunObservation{}, fmt.Errorf("providers: unsupported testrun observation version %d", observation.Version)
	}
	if observation.Repo == "" || observation.FailureRef == "" || observation.FailureRevision == "" ||
		observation.Operation == "" || observation.Test == "" || observation.Framework == "" {
		return TestRunObservation{}, errors.New("providers: testrun observation is missing identity fields")
	}
	if observation.Sequence == 0 {
		return TestRunObservation{}, errors.New("providers: testrun observation sequence must be positive")
	}
	if observation.ObservedAt.IsZero() || observation.ExpiresAt.IsZero() ||
		!observation.ExpiresAt.After(observation.ObservedAt) {
		return TestRunObservation{}, errors.New("providers: testrun observation has invalid timestamps")
	}
	for _, path := range observation.TracebackPaths {
		if !validRepoPath(path) {
			return TestRunObservation{}, fmt.Errorf("providers: invalid traceback path %q", path)
		}
	}
	return observation, nil
}

func (o TestRunObservation) matches(scope domain.Scope) bool {
	return o.Repo == scope.RepoID && o.Operation == scope.OperationID && o.Test == scope.TestID
}

func (o TestRunObservation) scopeFor(scope domain.Scope) domain.Scope {
	if scope.FailureRevision == "" {
		scope.FailureRevision = o.FailureRevision
	}
	if scope.RunID == "" {
		scope.RunID = "local"
	}
	if scope.JobID == "" {
		scope.JobID = o.Framework
	}
	if scope.JobAttempt == "" {
		scope.JobAttempt = "1"
	}
	return scope
}

func canonicalPathList(paths []string) string {
	var valid []string
	for _, p := range paths {
		if validRepoPath(p) {
			valid = append(valid, p)
		}
	}
	if len(valid) == 0 {
		return ""
	}
	slices.Sort(valid)
	return strings.Join(slices.Compact(valid), "\n")
}

func (o TestRunObservation) facts(scope domain.Scope) []domain.Fact {
	factScope := o.scopeFor(scope)
	fields := []struct {
		field string
		value string
	}{
		{"test.framework", o.Framework},
		{"test.node", o.TestNode},
		{"error.type", o.ErrorType},
		{"error.code", o.ErrorCode},
		{"error.signature", o.ErrorSignature},
		{"stack_tag", o.StackTag},
		{"traceback.path", canonicalPathList(o.TracebackPaths)},
	}
	facts := make([]domain.Fact, 0, len(fields))
	for _, field := range fields {
		if !o.Withdrawn && field.value == "" {
			continue
		}
		facts = append(facts, domain.Fact{
			Scope: factScope, Class: domain.Failure, Field: field.field, Stream: "test_runner",
			Sequence: o.Sequence, OccurredAt: o.ObservedAt, ReceivedAt: o.ObservedAt,
			ExpiresAt: o.ExpiresAt, Withdrawn: o.Withdrawn, Value: field.value,
			EvidenceRef: o.FailureRef,
		})
	}
	return facts
}

// Collect reads the local testrun file and returns whitelisted Failure facts
// when the observation matches scope.
func (p TestRunProvider) Collect(ctx context.Context, scope domain.Scope) ([]domain.Fact, error) {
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
