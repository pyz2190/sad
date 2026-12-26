package store

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/pyz2190/sad/internal/domain"
)

func TestIngestFactsOrdersPerStreamAndRollsBackOnError(t *testing.T) {
	ctx := context.Background()
	s, _ := newMigratedTest(t)
	now := time.Date(2026, 12, 20, 3, 0, 0, 0, time.UTC)
	run := Run{ID: "run", Scope: domain.Scope{RepoID: "checkout"}, CreatedAt: now, UpdatedAt: now}
	base := domain.Fact{Class: domain.Workspace, Field: "runtime.db_engine", Stream: "runtime", Sequence: 5, Value: "postgres"}
	stale, conflict, other, next := base, base, base, base
	stale.Sequence, conflict.Value = 4, "mysql"
	other.Field, other.Stream, other.Class = "project", "git", domain.Project
	next.Sequence, next.Withdrawn = 6, true
	got, err := s.IngestFacts(ctx, run, []domain.Fact{base, base, stale, conflict, other})
	want := []FactApplyResult{FactApplied, FactDuplicate, FactStale, FactConflict, FactApplied}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("results %v, want %v: %v", got, want, err)
	}
	run.Scope.Epoch = 7
	if _, err := s.IngestFacts(ctx, run, []domain.Fact{next, {}}); err == nil {
		t.Fatal("accepted malformed batch")
	}
	head, err := s.GetFactHead(ctx, "run", base.Field, base.Stream)
	if err != nil || !head.Conflict || head.Fact.Sequence != 5 || head.Fact.Withdrawn || head.Fact.Scope.Epoch != 0 {
		t.Fatalf("partial write: %+v %v", head, err)
	}
}

func TestIngestFactHeadSequenceConflictAndWithdrawal(t *testing.T) {
	ctx := context.Background()
	s, _ := newMigratedTest(t)
	t0 := time.Date(2026, 12, 20, 3, 0, 0, 0, time.UTC)
	scope := domain.Scope{RepoID: "checkout", TaskID: "task-1", AttemptID: "attempt-1", OperationID: "charge", TestID: "lock"}
	if err := s.PutRun(ctx, Run{ID: "run-1", Scope: scope}); err != nil {
		t.Fatal(err)
	}
	base := FactHead{
		RunID: "run-1",
		Fact: domain.Fact{
			Class: domain.Workspace, Field: "runtime.db_engine", Stream: "runtime",
			Sequence: 5, Value: "postgres", OccurredAt: t0, ReceivedAt: t0,
			ExpiresAt: t0.Add(time.Hour), EvidenceRef: "workspace:5",
		},
	}
	result, err := s.IngestFactHead(ctx, base)
	if err != nil || result != FactApplied {
		t.Fatalf("initial ingest result=%q err=%v", result, err)
	}
	result, err = s.IngestFactHead(ctx, base)
	if err != nil || result != FactDuplicate {
		t.Fatalf("duplicate ingest result=%q err=%v", result, err)
	}
	stale := base
	stale.Fact.Sequence = 4
	stale.Fact.Value = "mysql"
	result, err = s.IngestFactHead(ctx, stale)
	if err != nil || result != FactStale {
		t.Fatalf("stale ingest result=%q err=%v", result, err)
	}
	head, err := s.GetFactHead(ctx, "run-1", "runtime.db_engine", "runtime")
	if err != nil || head.Fact.Sequence != 5 || head.Fact.Value != "postgres" {
		t.Fatalf("head after stale=%+v err=%v", head, err)
	}

	conflicting := base
	conflicting.Fact.Value = "mysql"
	result, err = s.IngestFactHead(ctx, conflicting)
	if err != nil || result != FactConflict {
		t.Fatalf("conflict ingest result=%q err=%v", result, err)
	}
	head, err = s.GetFactHead(ctx, "run-1", "runtime.db_engine", "runtime")
	if err != nil || !head.Conflict || head.Fact.Value != "postgres" {
		t.Fatalf("head after conflict=%+v err=%v", head, err)
	}

	newer := base
	newer.Fact.Sequence = 6
	newer.Fact.Value = "mysql"
	result, err = s.IngestFactHead(ctx, newer)
	if err != nil || result != FactApplied {
		t.Fatalf("newer ingest result=%q err=%v", result, err)
	}
	head, err = s.GetFactHead(ctx, "run-1", "runtime.db_engine", "runtime")
	if err != nil || head.Conflict || head.Fact.Sequence != 6 || head.Fact.Value != "mysql" {
		t.Fatalf("head after newer=%+v err=%v", head, err)
	}

	withdrawn := newer
	withdrawn.Fact.Sequence = 7
	withdrawn.Fact.Withdrawn = true
	withdrawn.Fact.Value = ""
	result, err = s.IngestFactHead(ctx, withdrawn)
	if err != nil || result != FactApplied {
		t.Fatalf("withdrawal ingest result=%q err=%v", result, err)
	}
	head, err = s.GetFactHead(ctx, "run-1", "runtime.db_engine", "runtime")
	if err != nil || !head.Fact.Withdrawn || head.Fact.Sequence != 7 {
		t.Fatalf("head after withdrawal=%+v err=%v", head, err)
	}

	heads, err := s.ListFactHeads(ctx, "run-1")
	if err != nil || len(heads) != 1 || heads[0].Fact.Scope != scope {
		t.Fatalf("ListFactHeads=%+v err=%v", heads, err)
	}
}
