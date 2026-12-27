package providers

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/pyz2190/sad/internal/domain"
)

func TestTestRunProviderEmitsLocalFactsWithoutForgingCI(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	obs := TestRunObservation{
		Version:         1,
		Repo:            "demo/pyrepo",
		FailureRef:      "local-run-1",
		FailureRevision: "0123456789abcdef0123456789abcdef01234567",
		Operation:       "pytest",
		Test:            "test_parse_empty",
		Framework:       "pytest",
		TestNode:        "tests/test_parser.py::test_parse_empty",
		ErrorType:       "ValueError",
		ErrorSignature:  "empty_token_stream",
		TracebackPaths:  []string{"src/parser/lexer.py", "tests/test_parser.py"},
		Sequence:        1,
		ObservedAt:      now,
		ExpiresAt:       now.Add(10 * time.Minute),
	}
	raw, err := json.Marshal(obs)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "testrun.json")
	if err := os.WriteFile(file, raw, 0600); err != nil {
		t.Fatal(err)
	}
	p := TestRunProvider{File: file}
	scope := domain.Scope{RepoID: "demo/pyrepo", OperationID: "pytest", TestID: "test_parse_empty"}
	facts, err := p.Collect(context.Background(), scope)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, f := range facts {
		if f.Stream != "test_runner" {
			t.Fatalf("unexpected stream %q", f.Stream)
		}
		got[f.Field] = f.Value
	}
	if got["test.framework"] != "pytest" || got["error.type"] != "ValueError" || got["traceback.path"] != "src/parser/lexer.py\ntests/test_parser.py" {
		t.Fatalf("unexpected facts: %+v", got)
	}
	if _, forgedCI := got["ci.job"]; forgedCI {
		t.Fatalf("testrun must never forge ci.job")
	}
	if _, forgedDB := got["db.engine"]; forgedDB {
		t.Fatalf("testrun must never forge db.engine")
	}
}
