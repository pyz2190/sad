package store

import (
	"context"
	"fmt"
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

func TestCandidateBatchesKeepAuditAndIsolateSnapshots(t *testing.T) {
	ctx := context.Background()
	s, _ := newMigratedTest(t)
	for _, id := range []string{"run-a", "run-b"} {
		if err := s.PutRun(ctx, Run{ID: id, Scope: domain.Scope{RepoID: "checkout"}}); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Date(2026, 12, 20, 3, 0, 0, 0, time.UTC)
	fields := map[string]domain.ResolvedFact{"db.engine": {Verified: true, Value: "postgres"}}
	records := make([]DecisionRecord, 103)
	for i := range records {
		records[i] = DecisionRecord{RunID: "run-a", CreatedAt: now, SnapshotFields: fields,
			Decision: domain.Decision{ID: fmt.Sprintf("id-%d", i), RuleID: fmt.Sprintf("rule-%d", i),
				Mode: domain.Suggest, Result: domain.False, Action: domain.Abstain, SnapshotDigest: "digest"}}
	}
	records[101].RunID = "run-b"
	records[102].SnapshotFields = map[string]domain.ResolvedFact{"db.engine": {Verified: true, Value: "mysql"}}
	if err := s.RecordCandidates(ctx, records, "checkout", "req", "pin"); err != nil {
		t.Fatal(err)
	}
	var linked, events int
	if err := s.db.QueryRow("SELECT count(snapshot_ref) FROM decision").Scan(&linked); err != nil || linked != 100 {
		t.Fatalf("expected 100 linked snapshots, got %d: %v", linked, err)
	}
	if err := s.db.QueryRow("SELECT count(*) FROM event").Scan(&events); err != nil || events != 206 {
		t.Fatalf("expected 206 audit events, got %d: %v", events, err)
	}
	for _, id := range []string{"id-0", "id-49", "id-50", "id-100", "id-101", "id-102"} {
		want := "postgres"
		if id == "id-102" {
			want = "mysql"
		}
		record, err := s.GetDecision(ctx, id)
		if err != nil || record.SnapshotFields["db.engine"].Value != want {
			t.Fatalf("snapshot for %s: %+v %v", id, record, err)
		}
		for _, kind := range []string{"eligible", "retrieved"} {
			got, err := s.GetEvent(ctx, "checkout", "engine", kind+"-"+id)
			if err != nil || got.Event.DecisionID != id || string(got.Event.Kind) != kind || !got.ReceivedAt.Equal(now) {
				t.Fatalf("bad audit for %s: %+v %v", id, got, err)
			}
		}
	}
	// A conflict in the last chunk rolls back the first two chunks too.
	for i := 0; i < 102; i++ {
		records[i].Decision.ID = fmt.Sprintf("other-%d", i)
	}
	if err := s.RecordCandidates(ctx, records, "checkout", "retry", "pin"); err == nil {
		t.Fatal("expected duplicate id")
	}
	var partial int
	if err := s.db.QueryRow("SELECT (SELECT count(*) FROM decision WHERE request_id='retry') + (SELECT count(*) FROM event WHERE decision_id LIKE 'other-%')").Scan(&partial); err != nil || partial != 0 {
		t.Fatalf("partial commit: %d %v", partial, err)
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
