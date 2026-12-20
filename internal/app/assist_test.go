package app

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/pyz2190/sad/internal/domain"
	"github.com/pyz2190/sad/internal/gate"
	"github.com/pyz2190/sad/internal/store"
)

type recordingDrafter struct {
	calls      int
	input      gate.ModelInput
	suggestion gate.ModelSuggestion
	err        error
}

func (d *recordingDrafter) Suggest(ctx context.Context, input gate.ModelInput) (gate.ModelSuggestion, error) {
	d.calls++
	d.input = input
	if d.err != nil {
		return gate.ModelSuggestion{}, d.err
	}
	return d.suggestion, nil
}

func assistedSuggestion() gate.ModelSuggestion {
	return gate.ModelSuggestion{
		Hint: "Assisted hint: verify the current database before retrying.",
		IncludeAll: []store.ConditionSpec{
			{Field: "stage", Op: "eq", Values: []string{"fix_ci"}},
			{Field: "retry_safe", Op: "eq", Values: []string{"true"}},
		},
		IncludeAny: []store.ConditionSpec{},
		ExcludeAny: []store.ConditionSpec{},
	}
}

func makeAssistDraft(t *testing.T, f *proposeFixture) store.Draft {
	t.Helper()
	result, err := f.propose(qualifiedProposal())
	if err != nil {
		t.Fatal(err)
	}
	if result.Draft == nil || result.Decision.Outcome != gate.OutcomeDraft {
		t.Fatalf("propose did not create a template draft: %+v", result.Decision)
	}
	draft := *result.Draft
	draft.Rule.Owner = "Fictitious Owner"
	draft.SourceRef = "session-secret-123"
	draft.Summary = "Contact alice@example.com; IP 10.0.0.5; token=supersecret12345678901234567890; password=hunter2; path C:\\Users\\Alice\\notes.txt"
	draft.Rule.Hint = "Contact alice@example.com from 10.0.0.5; token=supersecret12345678901234567890; C:\\Users\\Alice\\notes.txt"
	draft.Rule.Evidence = []string{"logs/alice-private.log"}
	if err := f.db.PutDraft(context.Background(), draft); err != nil {
		t.Fatal(err)
	}
	return draft
}

func TestAssistDraftRequiresExplicitAuthorizationAndUsesRedactedInput(t *testing.T) {
	f := newProposeFixture(t)
	draft := makeAssistDraft(t, f)
	drafter := &recordingDrafter{suggestion: assistedSuggestion()}
	ctx := context.Background()

	disabled, err := AssistDraft(ctx, AssistDeps{Store: f.db}, AssistRequest{DraftID: draft.ID, Authorize: true})
	if err != nil || disabled.ModelCalled || disabled.Applied || disabled.Reason != AssistReasonDisabled {
		t.Fatalf("disabled result=%+v err=%v", disabled, err)
	}
	unauthorized, err := AssistDraft(ctx, AssistDeps{Store: f.db, Drafter: drafter}, AssistRequest{DraftID: draft.ID})
	if err != nil || unauthorized.ModelCalled || unauthorized.Applied || unauthorized.Reason != AssistReasonNotAuthorized {
		t.Fatalf("unauthorized result=%+v err=%v", unauthorized, err)
	}
	if drafter.calls != 0 {
		t.Fatalf("model called without explicit authorization: %d", drafter.calls)
	}

	now := time.Date(2031, 2, 3, 4, 5, 6, 0, time.UTC)
	assisted, err := AssistDraft(ctx, AssistDeps{
		Store: f.db, Drafter: drafter, Now: func() time.Time { return now },
	}, AssistRequest{DraftID: draft.ID, Authorize: true})
	if err != nil {
		t.Fatal(err)
	}
	if drafter.calls != 1 || !assisted.ModelCalled || !assisted.Applied ||
		assisted.Reason != AssistReasonAssisted {
		t.Fatalf("assisted result=%+v calls=%d", assisted, drafter.calls)
	}
	if assisted.Draft.Status != store.DraftPendingReview ||
		assisted.Draft.Rule.Hint != assistedSuggestion().Hint ||
		!reflect.DeepEqual(assisted.Draft.Rule.IncludeAll, []domain.Condition{
			{Field: "stage", Op: "eq", Values: []string{"fix_ci"}},
			{Field: "retry_safe", Op: "eq", Values: []string{"true"}},
		}) ||
		assisted.Draft.Rule.Owner != "Fictitious Owner" ||
		!reflect.DeepEqual(assisted.Draft.Rule.Evidence, []string{"logs/alice-private.log"}) ||
		assisted.Draft.Summary != draft.Summary || !assisted.Draft.UpdatedAt.Equal(now) {
		t.Fatalf("assisted draft = %+v", assisted.Draft)
	}

	inputJSON, err := json.Marshal(drafter.input)
	if err != nil {
		t.Fatal(err)
	}
	inputText := string(inputJSON)
	for _, secret := range []string{
		"Fictitious Owner", "session-secret-123", "alice-private.log",
		"alice@example.com", "10.0.0.5", "supersecret12345678901234567890",
		"hunter2", "C:\\\\Users\\\\Alice", "owner\"", "source_ref", "evidence", "watch_paths",
	} {
		if strings.Contains(inputText, secret) {
			t.Fatalf("model input leaked %q: %s", secret, inputText)
		}
	}
	for _, marker := range []string{"[email]", "[ip]", "[secret]", "[userpath]"} {
		if !strings.Contains(inputText, marker) {
			t.Fatalf("model input missing redaction marker %q: %s", marker, inputText)
		}
	}
	stored, err := f.db.GetDraft(ctx, draft.ID)
	if err != nil || stored.Rule.Hint != assistedSuggestion().Hint || stored.Status != store.DraftPendingReview {
		t.Fatalf("stored assisted draft=%+v err=%v", stored, err)
	}

	// Withdrawing authorization makes no further model call.
	withdrawn, err := AssistDraft(ctx, AssistDeps{Store: f.db, Drafter: drafter}, AssistRequest{DraftID: draft.ID})
	if err != nil || withdrawn.ModelCalled || withdrawn.Applied || withdrawn.Reason != AssistReasonNotAuthorized {
		t.Fatalf("withdrawn result=%+v err=%v", withdrawn, err)
	}
	if drafter.calls != 1 || withdrawn.Draft.Rule.Hint != assistedSuggestion().Hint {
		t.Fatalf("withdrawal changed calls=%d hint=%q", drafter.calls, withdrawn.Draft.Rule.Hint)
	}
}

func TestAssistDraftFallsBackOnModelFailureAndInvalidSuggestion(t *testing.T) {
	f := newProposeFixture(t)
	draft := makeAssistDraft(t, f)
	ctx := context.Background()
	originalHint := draft.Rule.Hint

	failing := &recordingDrafter{err: errors.New("model timeout")}
	result, err := AssistDraft(ctx, AssistDeps{Store: f.db, Drafter: failing}, AssistRequest{DraftID: draft.ID, Authorize: true})
	if err != nil || !result.ModelCalled || result.Applied || result.Reason != AssistReasonModelFailed ||
		result.Draft.Rule.Hint != originalHint {
		t.Fatalf("model failure result=%+v err=%v", result, err)
	}
	if failing.calls != 1 {
		t.Fatalf("failing drafter calls=%d", failing.calls)
	}
	stored, err := f.db.GetDraft(ctx, draft.ID)
	if err != nil || stored.Rule.Hint != originalHint || stored.Status != store.DraftPendingReview {
		t.Fatalf("model failure changed stored template: %+v err=%v", stored, err)
	}

	invalid := &recordingDrafter{suggestion: gate.ModelSuggestion{Hint: "<script>alert(1)</script>"}}
	result, err = AssistDraft(ctx, AssistDeps{Store: f.db, Drafter: invalid}, AssistRequest{DraftID: draft.ID, Authorize: true})
	if err != nil || !result.ModelCalled || result.Applied || result.Reason != AssistReasonInvalidSuggestion ||
		result.Draft.Rule.Hint != originalHint {
		t.Fatalf("invalid suggestion result=%+v err=%v", result, err)
	}
	if _, err := f.db.GetDraft(ctx, draft.ID); err != nil {
		t.Fatal(err)
	}
}

func TestAssistDraftDoesNotCallModelForNonPendingDraft(t *testing.T) {
	f := newProposeFixture(t)
	draft := makeAssistDraft(t, f)
	draft.Status = store.DraftApproved
	if err := f.db.PutDraft(context.Background(), draft); err != nil {
		t.Fatal(err)
	}
	drafter := &recordingDrafter{suggestion: assistedSuggestion()}
	result, err := AssistDraft(context.Background(), AssistDeps{Store: f.db, Drafter: drafter},
		AssistRequest{DraftID: draft.ID, Authorize: true})
	if err != nil || result.ModelCalled || result.Applied || result.Reason != AssistReasonNotPending {
		t.Fatalf("non-pending result=%+v err=%v", result, err)
	}
	if drafter.calls != 0 {
		t.Fatalf("model called for non-pending draft: %d", drafter.calls)
	}
}
