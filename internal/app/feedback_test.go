package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pyz2190/sad/internal/domain"
	"github.com/pyz2190/sad/internal/feedback"
	"github.com/pyz2190/sad/internal/gate"
	"github.com/pyz2190/sad/internal/store"
)

type feedbackFixture struct {
	state      *store.Store
	gate       *gate.DeliveryGate
	now        time.Time
	decisionID string
}

func newFeedbackFixture(t *testing.T) *feedbackFixture {
	t.Helper()
	ctx := context.Background()
	state, err := store.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = state.Close() })
	if err := state.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 25, 2, 0, 0, 0, time.UTC)
	commit := strings.Repeat("a", 40)
	policy := &store.TrustPolicy{
		Version: store.TrustConfigVersion,
		Repositories: []store.TrustedRepository{{
			RepoID: "checkout", Root: t.TempDir(), Branch: "main",
			Commit: commit, SyncedAt: now.Add(-time.Hour),
		}},
	}
	if err := state.PutRun(ctx, store.Run{ID: "run-1", Scope: domain.Scope{
		RepoID: "checkout", TaskID: "dsh/t9", AttemptID: "2",
		BaseRevision: commit, OperationID: "charge", TestID: "lock", Epoch: 8,
	}}); err != nil {
		t.Fatal(err)
	}
	decision := domain.Decision{
		ID: "d-1", RuleID: "payment.retry", Revision: 3,
		Mode: domain.Suggest, Result: domain.True, Action: domain.Apply,
		Missing: []string{}, EvidenceRefs: []string{},
	}
	if err := state.InsertDecision(ctx, store.DecisionRecord{
		RunID: "run-1", Decision: decision, CreatedAt: now.Add(-2 * time.Minute),
		SnapshotFields: map[string]domain.ResolvedFact{
			"db.engine":         {Verified: true, Value: "postgres"},
			"runtime.db_engine": {Verified: true, Value: "mysql"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := state.InsertEvent(ctx, domain.Event{
		Version: 1, Repo: "checkout", Source: "engine", EventID: "sent-d-1",
		DecisionID: "d-1", Kind: domain.Delivered, OccurredAt: now.Add(-time.Minute),
	}, now.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	return &feedbackFixture{
		state: state,
		gate:  gate.NewDeliveryGate(policy, nil, state, gate.FixedClock{Time: now}),
		now:   now, decisionID: "d-1",
	}
}

func (f *feedbackFixture) deps() FeedbackDeps {
	return FeedbackDeps{Gate: f.gate, InRepo: func(domain.TrustedRef) bool { return true }}
}

func (f *feedbackFixture) event(eventID string, kind domain.EventKind) domain.Event {
	return domain.Event{
		Version: 1, Repo: "checkout", Source: "dsh", EventID: eventID,
		DecisionID: f.decisionID, Kind: kind, OccurredAt: f.now.Add(-30 * time.Second),
	}
}

func TestRecordFeedbackIdempotentConflictAndOwnership(t *testing.T) {
	ctx := context.Background()
	f := newFeedbackFixture(t)
	received := f.event("ev-1", domain.Received)
	result, err := RecordFeedback(ctx, f.deps(), received, false)
	if err != nil || !result.Inserted || result.Duplicate {
		t.Fatalf("first feedback result=%+v err=%v", result, err)
	}
	result, err = RecordFeedback(ctx, f.deps(), received, false)
	if err != nil || result.Inserted || !result.Duplicate {
		t.Fatalf("duplicate feedback result=%+v err=%v", result, err)
	}
	conflict := received
	conflict.Kind = domain.Exposed
	result, err = RecordFeedback(ctx, f.deps(), conflict, false)
	if !errors.Is(err, ErrConflictingFeedback) || !result.Conflict {
		t.Fatalf("conflicting feedback result=%+v err=%v", result, err)
	}
	conflicts, err := f.state.ListEventConflicts(ctx, "checkout")
	if err != nil || len(conflicts) != 1 || conflicts[0].EventID != "ev-1" {
		t.Fatalf("stored conflicts=%+v err=%v", conflicts, err)
	}
	record, err := f.state.GetEvent(ctx, "checkout", "dsh", "ev-1")
	if err != nil || !record.Conflict {
		t.Fatalf("original event was not isolated: %+v err=%v", record, err)
	}

	unknown := f.event("ev-2", domain.Received)
	unknown.DecisionID = "missing-decision"
	if _, err := RecordFeedback(ctx, f.deps(), unknown, false); !errors.Is(err, ErrInvalidFeedback) {
		t.Fatalf("unknown decision err=%v", err)
	}
	wrongSource := f.event("ev-3", domain.Received)
	wrongSource.Source = "codex"
	if _, err := RecordFeedback(ctx, f.deps(), wrongSource, false); !errors.Is(err, ErrInvalidFeedback) {
		t.Fatalf("wrong source err=%v", err)
	}
	wrongRepo := f.event("ev-4", domain.Received)
	wrongRepo.Repo = "other"
	if _, err := RecordFeedback(ctx, f.deps(), wrongRepo, false); !errors.Is(err, ErrInvalidFeedback) {
		t.Fatalf("wrong repo err=%v", err)
	}
	invalidKind := f.event("ev-5", domain.Delivered)
	if _, err := RecordFeedback(ctx, f.deps(), invalidKind, false); !errors.Is(err, ErrInvalidFeedback) {
		t.Fatalf("invalid kind err=%v", err)
	}
}

func TestRecordFeedbackReplayDoesNotEnterRealAdoption(t *testing.T) {
	ctx := context.Background()
	f := newFeedbackFixture(t)
	if _, err := RecordFeedback(ctx, f.deps(), f.event("ev-received", domain.Received), false); err != nil {
		t.Fatal(err)
	}
	if _, err := RecordFeedback(ctx, f.deps(), f.event("ev-replay", domain.Adopted), true); err != nil {
		t.Fatal(err)
	}
	events, err := f.state.ListEvents(ctx, "checkout")
	if err != nil {
		t.Fatal(err)
	}
	conflicts, err := f.state.ListEventConflicts(ctx, "checkout")
	if err != nil {
		t.Fatal(err)
	}
	summary := feedback.Summarize(events, conflicts)
	if summary.Real[domain.Adopted] != 0 || summary.Replay[domain.Adopted] != 1 {
		t.Fatalf("replay entered real adoption: %+v", summary)
	}
	if got := feedback.AdoptionStatusFor(events, f.decisionID); got != feedback.AdoptionUnknown {
		t.Fatalf("replay-only adoption status=%q", got)
	}

	if _, err := RecordFeedback(ctx, f.deps(), f.event("ev-adopted", domain.Adopted), false); err != nil {
		t.Fatal(err)
	}
	events, err = f.state.ListEvents(ctx, "checkout")
	if err != nil {
		t.Fatal(err)
	}
	if got := feedback.AdoptionStatusFor(events, f.decisionID); got != feedback.AdoptionAdopted {
		t.Fatalf("confirmed adoption status=%q", got)
	}
	summary = feedback.Summarize(events, conflicts)
	if summary.Real[domain.Adopted] != 1 || summary.Replay[domain.Adopted] != 1 {
		t.Fatalf("adoption summary=%+v", summary)
	}
}

func TestPreviewAndConfirmC48Export(t *testing.T) {
	ctx := context.Background()
	f := newFeedbackFixture(t)
	raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "payment", "C48.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	want := strings.TrimSpace(string(raw))
	preview, err := PreviewC48(ctx, f.state, f.decisionID)
	if err != nil {
		t.Fatal(err)
	}
	if preview.Line != want || preview.Case.ExpectedAction != domain.Abstain {
		t.Fatalf("preview=%+v", preview)
	}
	path := filepath.Join(t.TempDir(), "C48.jsonl")
	if err := ConfirmExportC48(ctx, f.state, f.decisionID, path, false); err == nil {
		t.Fatal("unconfirmed export succeeded")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unconfirmed export wrote file: %v", err)
	}
	if err := ConfirmExportC48(ctx, f.state, f.decisionID, path, true); err != nil {
		t.Fatal(err)
	}
	exported, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(exported) != want+"\n" {
		t.Fatalf("exported C48=%q want=%q", exported, want+"\n")
	}
	if err := ConfirmExportC48(ctx, f.state, f.decisionID, path, true); err == nil {
		t.Fatal("second export overwrote existing file")
	}
}

func TestDecodeFeedbackStrictness(t *testing.T) {
	valid := `{"v":1,"repo":"checkout","source":"dsh","event_id":"ev-1","decision_id":"d-1","kind":"received","occurred_at":"2026-12-25T01:00:00Z"}`
	if _, err := DecodeFeedback(strings.NewReader(valid)); err != nil {
		t.Fatalf("valid feedback: %v", err)
	}
	unknown := `{"v":1,"repo":"checkout","source":"dsh","event_id":"ev-1","decision_id":"d-1","kind":"received","occurred_at":"2026-12-25T01:00:00Z","extra":true}`
	if _, err := DecodeFeedback(strings.NewReader(unknown)); err == nil {
		t.Fatal("unknown field accepted")
	}
	duplicate := `{"v":1,"v":1,"repo":"checkout","source":"dsh","event_id":"ev-1","decision_id":"d-1","kind":"received","occurred_at":"2026-12-25T01:00:00Z"}`
	if _, err := DecodeFeedback(strings.NewReader(duplicate)); err == nil {
		t.Fatal("duplicate key accepted")
	}
}
