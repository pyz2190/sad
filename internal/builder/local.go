package builder

import (
	"context"
	"time"

	"github.com/pyz2190/sad/internal/domain"
)

// Local represents a complete observation from an authorized, out-of-tree
// export. No field here is populated from the host's request.
type Local struct {
	Repo            string    `json:"repo"`
	Commit          string    `json:"commit"`
	FailureRef      string    `json:"failure_ref"`
	FailureRevision string    `json:"failure_revision"`
	Run             string    `json:"run"`
	Job             string    `json:"job"`
	JobAttempt      string    `json:"job_attempt"`
	Stage           string    `json:"stage"`
	Operation       string    `json:"operation"`
	Test            string    `json:"test"`
	Path            string    `json:"path"`
	Code            string    `json:"error_code"`
	Stack           string    `json:"stack_tag"`
	Historical      string    `json:"db_engine"`
	Current         string    `json:"runtime_db_engine"`
	Proof           string    `json:"proof_digest"`
	Safe            *bool     `json:"retry_safe"`
	Sequence        uint64    `json:"sequence"`
	ObservedAt      time.Time `json:"observed_at"`
	ExpiresAt       time.Time `json:"expires_at"`
}

func (o Local) Collect(ctx context.Context, s domain.Scope) ([]domain.Fact, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var facts []domain.Fact
	add := func(field, value, stream string) {
		if value == "" {
			return
		}
		f := domain.Fact{Scope: s, Field: field, Value: value, Class: registry[field].Class, Stream: stream, Sequence: o.Sequence, OccurredAt: o.ObservedAt, ReceivedAt: o.ObservedAt, ExpiresAt: o.ExpiresAt, EvidenceRef: o.FailureRef}
		if field == "retry_safe" {
			f.DependencyDigest = o.Proof
		}
		facts = append(facts, f)
	}
	add("project", o.Repo, "git")
	add("ci.job", o.Job, "ci")
	add("error.code", o.Code, "ci")
	add("stack_tag", o.Stack, "ci")
	add("db.engine", o.Historical, "ci")
	add("path", o.Path, "workspace")
	add("stage", o.Stage, "workspace")
	add("runtime.db_engine", o.Current, "runtime")
	if o.Safe != nil {
		if *o.Safe {
			add("retry_safe", "true", "proof")
		} else {
			add("retry_safe", "false", "proof")
		}
	}
	return facts, nil
}
