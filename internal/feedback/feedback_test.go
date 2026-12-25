package feedback

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pyz2190/sad/internal/domain"
	"github.com/pyz2190/sad/internal/store"
)

func c48Decision() store.DecisionRecord {
	return store.DecisionRecord{
		Decision: domain.Decision{RuleID: "payment.retry", Action: domain.Abstain},
		SnapshotFields: map[string]domain.ResolvedFact{
			"db.engine":         {Verified: true, Value: "postgres"},
			"runtime.db_engine": {Verified: true, Value: "mysql"},
		},
	}
}

func TestBuildC48MatchesCheckedInFixture(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "payment", "C48.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	want := strings.TrimSpace(string(raw))
	counterexample, err := BuildC48(c48Decision())
	if err != nil {
		t.Fatal(err)
	}
	line, err := counterexample.JSONLine()
	if err != nil {
		t.Fatal(err)
	}
	if string(line) != want {
		t.Fatalf("C48 line=%s\nwant=%s", line, want)
	}
	if counterexample.ExpectedAction != domain.Abstain || len(counterexample.Given) != 2 {
		t.Fatalf("C48=%+v", counterexample)
	}
	if strings.Contains(want, `"text"`) || strings.Contains(want, `"owner"`) ||
		strings.Contains(want, `"session"`) || strings.Contains(want, `"credential"`) {
		t.Fatalf("C48 leaked extra fields: %s", want)
	}
}

func TestBuildC48RejectsNonC48Decisions(t *testing.T) {
	record := c48Decision()
	record.Decision.RuleID = "other.rule"
	if _, err := BuildC48(record); err == nil {
		t.Fatal("wrong rule exported C48")
	}
	record = c48Decision()
	record.SnapshotFields["runtime.db_engine"] = domain.ResolvedFact{Value: "mysql", Verified: false}
	if _, err := BuildC48(record); err == nil {
		t.Fatal("unverified fact exported C48")
	}
	record = c48Decision()
	record.SnapshotFields["runtime.db_engine"] = domain.ResolvedFact{Value: "postgres", Verified: true}
	if _, err := BuildC48(record); err == nil {
		t.Fatal("non-MySQL runtime exported C48")
	}
	record = c48Decision()
	delete(record.SnapshotFields, "db.engine")
	if _, err := BuildC48(record); err == nil {
		t.Fatal("missing historical DB exported C48")
	}
}

func TestSummarizeSeparatesReplayAndUnknownAdoption(t *testing.T) {
	events := []store.EventRecord{
		{Event: domain.Event{DecisionID: "d-real", Kind: domain.Adopted}},
		{Event: domain.Event{DecisionID: "d-real", Kind: domain.Received}},
		{Event: domain.Event{DecisionID: "d-replay", Kind: domain.Adopted}, Replay: true},
		{Event: domain.Event{DecisionID: "d-conflict", Kind: domain.Adopted}, Conflict: true},
		{Event: domain.Event{DecisionID: "d-delivered", Kind: domain.Delivered}},
	}
	conflicts := []store.EventConflictRecord{{Repo: "checkout", Source: "dsh", EventID: "c-1"}}
	summary := Summarize(events, conflicts)
	if summary.Real[domain.Adopted] != 1 || summary.Real[domain.Received] != 1 ||
		summary.Real[domain.Delivered] != 1 || summary.Replay[domain.Adopted] != 1 ||
		summary.Conflicts != 1 {
		t.Fatalf("summary=%+v", summary)
	}
	cases := map[string]AdoptionStatus{
		"d-real":      AdoptionAdopted,
		"d-replay":    AdoptionUnknown,
		"d-conflict":  AdoptionUnknown,
		"d-delivered": AdoptionUnknown,
		"d-missing":   AdoptionUnknown,
	}
	for decisionID, want := range cases {
		if got := AdoptionStatusFor(events, decisionID); got != want {
			t.Fatalf("adoption %s=%q want %q", decisionID, got, want)
		}
	}
}
