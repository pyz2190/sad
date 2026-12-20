package gate

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/pyz2190/sad/internal/domain"
	"github.com/pyz2190/sad/internal/store"
)

func assistBaseRule(t *testing.T) domain.Rule {
	t.Helper()
	rule, err := store.BuildRule(store.RuleSpec{
		ID: "payment.retry.v2", Owner: "Fictitious Owner", Project: "checkout",
		Kind: "correction", Risk: "medium", Revision: 4,
		IncludeAll: []store.ConditionSpec{
			{Field: "path", Op: "prefix", Values: []string{"service/payment/"}},
			{Field: "actor", Op: "eq", Values: []string{"alice@example.com"}},
		},
		NoExclusionsConfirmed: true,
		Evidence:              []string{"logs/alice-private.log"},
		WatchPaths:            []string{"service/payment/charge.go"},
		Suite:                 "payment_valid",
		Hint:                  "Contact alice@example.com from 10.0.0.5; token=supersecret12345678901234567890; password=hunter2; C:\\Users\\Alice\\notes.txt",
	})
	if err != nil {
		t.Fatal(err)
	}
	return rule
}

func TestBuildModelInputRedactsAndOmitsSensitiveFields(t *testing.T) {
	rule := assistBaseRule(t)
	draft := store.Draft{
		ID: "draft-1", RepoID: "checkout", Fingerprint: "sha256:fingerprint",
		Project: "checkout", Failure: "flaky_db_lock", Operation: "charge",
		Summary: "Contact alice@example.com; IP 10.0.0.5; token=supersecret12345678901234567890; path C:\\Users\\Alice\\notes.txt",
		Rule:    rule, SourceKind: "review", SourceRef: "session-secret-123",
	}
	input := BuildModelInput(draft)
	raw, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for _, secret := range []string{
		"Fictitious Owner", "session-secret-123", "alice-private.log", "review-42",
		"alice@example.com", "10.0.0.5", "C:\\\\Users\\\\Alice", "supersecret12345678901234567890",
		"hunter2", "service/payment/charge.go", "owner\"", "source_ref", "evidence", "watch_paths",
	} {
		if strings.Contains(text, secret) {
			t.Fatalf("model input leaked %q: %s", secret, text)
		}
	}
	for _, marker := range []string{"[email]", "[ip]", "[secret]", "[userpath]"} {
		if !strings.Contains(text, marker) {
			t.Fatalf("model input missing redaction marker %q: %s", marker, text)
		}
	}
	if input.RuleID != "payment.retry.v2" || input.Project != "checkout" ||
		input.Failure != "flaky_db_lock" || input.Operation != "charge" {
		t.Fatalf("allowed model input fields changed: %+v", input)
	}
}

func TestDecodeSuggestionRejectsPrivilegedFieldsAndDuplicates(t *testing.T) {
	valid := `{"hint":"new hint","include_all":[{"field":"stage","op":"eq","values":["fix_ci"]}],"include_any":[],"exclude_any":[]}`
	if _, err := DecodeSuggestion([]byte(valid)); err != nil {
		t.Fatalf("valid suggestion rejected: %v", err)
	}
	for name, raw := range map[string]string{
		"authorized": `{"hint":"x","authorized":true}`,
		"verified":   `{"hint":"x","verified":true}`,
		"status":     `{"hint":"x","status":"approved"}`,
		"duplicate":  `{"hint":"x","hint":"y"}`,
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := DecodeSuggestion([]byte(raw)); err == nil {
				t.Fatal("DecodeSuggestion accepted forbidden or duplicate field")
			}
		})
	}
}

func TestApplySuggestionOnlyChangesEditableFields(t *testing.T) {
	base := assistBaseRule(t)
	suggestion := ModelSuggestion{
		Hint: "Verify the current database before retrying.",
		IncludeAll: []store.ConditionSpec{
			{Field: "stage", Op: "eq", Values: []string{"fix_ci"}},
			{Field: "retry_safe", Op: "eq", Values: []string{"true"}},
		},
	}
	updated, err := ApplySuggestion(base, suggestion)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Hint != suggestion.Hint || len(updated.IncludeAll) != 2 ||
		updated.IncludeAll[0].Field != "stage" || updated.Digest == base.Digest || updated.Digest == "" {
		t.Fatalf("updated rule = %+v", updated)
	}
	if updated.Owner != base.Owner || updated.Evidence[0] != base.Evidence[0] ||
		updated.Suite != base.Suite || updated.WatchPaths[0] != base.WatchPaths[0] ||
		updated.Revision != base.Revision || updated.NoExclusionsConfirmed != base.NoExclusionsConfirmed ||
		updated.ExpiresAt != base.ExpiresAt {
		t.Fatalf("model changed non-editable fields: base=%+v updated=%+v", base, updated)
	}
	if _, err := ApplySuggestion(base, ModelSuggestion{
		Hint:       "x",
		IncludeAll: []store.ConditionSpec{{Field: "stage", Op: "glob", Values: []string{"fix_ci"}}},
	}); err == nil {
		t.Fatal("ApplySuggestion accepted illegal operator")
	}
	if _, err := ApplySuggestion(base, ModelSuggestion{Hint: "<script>alert(1)</script>"}); err == nil {
		t.Fatal("ApplySuggestion accepted executable content")
	}
}
