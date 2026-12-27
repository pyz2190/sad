package matcher

import (
	"testing"

	"github.com/pyz2190/sad/internal/domain"
)

func TestMultiValueFactsThreeValuedLogic(t *testing.T) {
	rule := domain.Rule{
		ID: "py.parser.empty_input",
		IncludeAll: []domain.Condition{
			{Field: "test.framework", Op: "eq", Values: []string{"pytest"}},
			{Field: "error.type", Op: "eq", Values: []string{"ValueError"}},
			{Field: "changed_paths", Op: "prefix", Values: []string{"src/parser/"}},
		},
		IncludeAny: []domain.Condition{
			{Field: "traceback.path", Op: "in", Values: []string{"src/parser/lexer.py", "src/parser/ast.py"}},
		},
		ExcludeAny: []domain.Condition{
			{Field: "runtime.python", Op: "neq", Values: []string{"3.12"}},
			{Field: "changed_paths", Op: "eq", Values: []string{"src/parser/legacy.py"}},
		},
	}

	snap := domain.Snapshot{
		Fields: map[string]domain.ResolvedFact{
			"test.framework": {Verified: true, Value: "pytest"},
			"error.type":     {Verified: true, Value: "ValueError"},
			"changed_paths":  {Verified: true, Value: "README.md\nsrc/parser/lexer.py"},
			"traceback.path": {Verified: true, Value: "tests/test_lexer.py\nsrc/parser/lexer.py"},
			"runtime.python": {Verified: true, Value: "3.12"},
		},
	}

	if got := Match(rule, snap); got.Truth != domain.True || len(got.Missing) != 0 {
		t.Fatalf("expected True for matching multi-value paths, got %+v", got)
	}

	// Excluded path present in multi-value changed_paths must force False.
	excludedSnap := domain.Snapshot{Fields: map[string]domain.ResolvedFact{
		"test.framework": {Verified: true, Value: "pytest"},
		"error.type":     {Verified: true, Value: "ValueError"},
		"changed_paths":  {Verified: true, Value: "src/parser/legacy.py\nsrc/parser/lexer.py"},
		"traceback.path": {Verified: true, Value: "src/parser/lexer.py"},
		"runtime.python": {Verified: true, Value: "3.12"},
	}}
	if got := Match(rule, excludedSnap); got.Truth != domain.False {
		t.Fatalf("expected False when excluded path is in changed_paths, got %+v", got)
	}

	// Missing runtime.python with all include conditions satisfied must yield Unknown with missing field.
	unknownSnap := domain.Snapshot{Fields: map[string]domain.ResolvedFact{
		"test.framework": {Verified: true, Value: "pytest"},
		"error.type":     {Verified: true, Value: "ValueError"},
		"changed_paths":  {Verified: true, Value: "src/parser/lexer.py"},
		"traceback.path": {Verified: true, Value: "src/parser/lexer.py"},
	}}
	got := Match(rule, unknownSnap)
	if got.Truth != domain.Unknown || len(got.Missing) != 1 || got.Missing[0] != "runtime.python" {
		t.Fatalf("expected Unknown missing runtime.python, got %+v", got)
	}
}
