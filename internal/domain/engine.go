package domain

import (
	"context"
	"time"
)

// Scope separates the local attempt from the original failing CI job.
type Scope struct {
	RepoID, TaskID, AttemptID       string
	BaseRevision, WorkingRevision   string
	FailureRevision, RunID, JobID   string
	JobAttempt, OperationID, TestID string
	Epoch                           uint64
}

type FactClass string

const (
	Project      FactClass = "project"
	Failure      FactClass = "failure"
	Workspace    FactClass = "workspace"
	Verification FactClass = "verification"
)

// Fact is an observation, prior to source resolution. Priority is determined
// by the local field registry, never by the observation itself.
type Fact struct {
	Scope                             Scope
	Class                             FactClass
	Field, Stream                     string
	Sequence                          uint64
	OccurredAt, ReceivedAt, ExpiresAt time.Time
	Withdrawn                         bool
	Value                             string // canonical scalar, e.g. "postgres" or "true"
	EvidenceRef, DependencyDigest     string
}

type ResolvedFact struct {
	Verified             bool
	Value, UnknownReason string
	Refs                 []string
	ExpiresAt            time.Time
}

type Snapshot struct {
	Scope                                 Scope
	AsOf                                  time.Time
	Fields                                map[string]ResolvedFact
	Digest, BuilderVersion, ParserVersion string
}

type Truth uint8

const (
	Unknown Truth = iota
	False
	True
)

// Condition is the compiled form. The rule compiler validates types before
// normalization. Only "in" can take more than one value.
type Condition struct {
	Field, Op string
	Values    []string
}

type Rule struct {
	ID, Owner, Project, Kind, Risk     string
	Revision                           uint64
	ExpiresAt                          time.Time
	IncludeAll, IncludeAny, ExcludeAny []Condition
	NoExclusionsConfirmed              bool
	Evidence, WatchPaths               []string
	Suite, Hint, Digest                string
}

// TrustedRef is resolved from local configuration and a pinned Git commit.
type TrustedRef struct {
	RepoID, Root, Commit string
	SyncedAt             time.Time
}

type RuleSet struct {
	Ref    TrustedRef
	Digest string
	Rules  []Rule
}

type Decision struct {
	ID, RuleID, RuleDigest, SnapshotDigest, PolicyVersion string
	Revision                                              uint64
	Mode                                                  Mode
	Result                                                Truth
	Action                                                Action
	Reason                                                string
	Missing, EvidenceRefs                                 []string
}

type Provider interface {
	Collect(context.Context, Scope) ([]Fact, error)
}

type RuleStore interface {
	Load(context.Context, TrustedRef) (RuleSet, error)
}

// SemanticRecall may nominate IDs from an already permitted set. Callers
// must still run the same matcher and policy as for lexical candidates.
type SemanticRecall interface {
	Candidates(context.Context, Snapshot, []Rule) ([]string, error)
}
