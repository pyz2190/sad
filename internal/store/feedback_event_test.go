package store

import (
	"context"
	"testing"
	"time"

	"github.com/pyz2190/sad/internal/domain"
)

func TestIngestFeedbackEventIdempotencyConflictAndReplay(t *testing.T) {
	ctx := context.Background()
	s, _ := newMigratedTest(t)
	t0 := time.Date(2026, 12, 25, 2, 0, 0, 0, time.UTC)
	event := domain.Event{
		Version: 1, Repo: "checkout", Source: "dsh", EventID: "ev-1",
		DecisionID: "d-1", Kind: domain.Received, OccurredAt: t0,
	}
	result, err := s.IngestFeedbackEvent(ctx, event, t0.Add(time.Second), false)
	if err != nil || result != EventInserted {
		t.Fatalf("first result=%q err=%v", result, err)
	}
	result, err = s.IngestFeedbackEvent(ctx, event, t0.Add(2*time.Second), false)
	if err != nil || result != EventDuplicate {
		t.Fatalf("duplicate result=%q err=%v", result, err)
	}
	conflicting := event
	conflicting.Kind = domain.Exposed
	result, err = s.IngestFeedbackEvent(ctx, conflicting, t0.Add(3*time.Second), false)
	if err != nil || result != EventConflict {
		t.Fatalf("conflict result=%q err=%v", result, err)
	}
	record, err := s.GetEvent(ctx, "checkout", "dsh", "ev-1")
	if err != nil || !record.Conflict || record.PayloadDigest == "" {
		t.Fatalf("event after conflict=%+v err=%v", record, err)
	}
	conflicts, err := s.ListEventConflicts(ctx, "checkout")
	if err != nil || len(conflicts) != 1 || conflicts[0].Kind != domain.Exposed ||
		conflicts[0].EventID != "ev-1" || conflicts[0].PayloadDigest == "" {
		t.Fatalf("conflicts=%+v err=%v", conflicts, err)
	}
	events, err := s.ListEvents(ctx, "checkout")
	if err != nil || len(events) != 1 || !events[0].Conflict {
		t.Fatalf("events=%+v err=%v", events, err)
	}

	replay := event
	replay.EventID = "ev-replay"
	replay.Kind = domain.Adopted
	result, err = s.IngestFeedbackEvent(ctx, replay, t0.Add(4*time.Second), true)
	if err != nil || result != EventInserted {
		t.Fatalf("replay result=%q err=%v", result, err)
	}
	record, err = s.GetEvent(ctx, "checkout", "dsh", "ev-replay")
	if err != nil || !record.Replay || record.Conflict || record.Event.Kind != domain.Adopted {
		t.Fatalf("replay record=%+v err=%v", record, err)
	}

	// The same event id with a different replay flag is isolated, not overwritten.
	replayAsReal := replay
	result, err = s.IngestFeedbackEvent(ctx, replayAsReal, t0.Add(5*time.Second), false)
	if err != nil || result != EventConflict {
		t.Fatalf("replay-as-real result=%q err=%v", result, err)
	}
}

func TestDecisionSnapshotFieldsRoundTrip(t *testing.T) {
	ctx := context.Background()
	s, _ := newMigratedTest(t)
	if err := s.PutRun(ctx, Run{ID: "run-1", Scope: domain.Scope{RepoID: "checkout"}}); err != nil {
		t.Fatal(err)
	}
	record := DecisionRecord{
		RunID: "run-1",
		Decision: domain.Decision{
			ID: "d-1", RuleID: "payment.retry", Revision: 3,
			Mode: domain.Suggest, Result: domain.False, Action: domain.Abstain,
			Missing: []string{}, EvidenceRefs: []string{},
		},
		SnapshotFields: map[string]domain.ResolvedFact{
			"db.engine":         {Verified: true, Value: "postgres"},
			"runtime.db_engine": {Verified: true, Value: "mysql"},
		},
	}
	if err := s.InsertDecision(ctx, record); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetDecision(ctx, "d-1")
	if err != nil {
		t.Fatal(err)
	}
	if got.SnapshotFields["db.engine"].Value != "postgres" ||
		got.SnapshotFields["runtime.db_engine"].Value != "mysql" ||
		!got.SnapshotFields["db.engine"].Verified {
		t.Fatalf("snapshot fields=%+v", got.SnapshotFields)
	}
}
