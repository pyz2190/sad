package policy

import (
	"context"
	"testing"

	"github.com/pyz2190/sad/internal/domain"
)

func TestLocalFailureAndTracebackRecall(t *testing.T) {
	rule := domain.Rule{
		ID:       "py.json.nan_handling",
		Revision: 1,
		Project:  "demo",
		Evidence: []string{"commit-abc"},
		Hint:     "Check allow_nan=False before serializing floats in the parser module; keep existing NaN rejection tests passing.",
		IncludeAll: []domain.Condition{
			{Field: "error.type", Op: "eq", Values: []string{"ValueError"}},
			{Field: "traceback.path", Op: "prefix", Values: []string{"pkg/serializer/"}},
		},
		NoExclusionsConfirmed: true,
	}
	snap := domain.Snapshot{
		Fields: map[string]domain.ResolvedFact{
			"error.type":     {Verified: true, Value: "ValueError"},
			"traceback.path": {Verified: true, Value: "tests/test_ser.py\npkg/serializer/json.py"},
		},
	}
	ids := Expand(context.Background(), snap, []domain.Rule{rule}, nil)
	if !ids[rule.ID] {
		t.Fatalf("expected generic error.type/traceback.path rule to be recalled")
	}
	cand := Evaluate(rule, snap, domain.Suggest)
	if cand.Decision.Action != domain.Apply {
		t.Fatalf("expected apply, got %+v", cand.Decision)
	}
}
