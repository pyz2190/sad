package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pyz2190/sad/internal/domain"
)

type diagRecorder struct {
	mu  sync.Mutex
	got []Diagnostic
}

func (r *diagRecorder) add(d Diagnostic) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.got = append(r.got, d)
}

func (r *diagRecorder) all() []Diagnostic {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]Diagnostic(nil), r.got...)
}

func openTest(t *testing.T, path string, opts ...Option) *Store {
	t.Helper()
	s, err := Open(context.Background(), path, opts...)
	if err != nil {
		t.Fatalf("Open(%q): %v", path, err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func newMigratedTest(t *testing.T, opts ...Option) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "devcontext.db")
	s := openTest(t, path, opts...)
	if err := s.Migrate(context.Background()); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	return s, path
}

func tableNames(t *testing.T, s *Store) []string {
	t.Helper()
	rows, err := s.db.Query(`SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		names = append(names, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return names
}

func TestMigrateCreatesSchemaAndIsIdempotent(t *testing.T) {
	ctx := context.Background()
	s, _ := newMigratedTest(t)

	want := []string{
		"decision", "draft", "event", "event_conflict", "export_head", "fact_head", "proposal_gate",
		"repo_state", "review_log", "rule_index", "rule_state", "run",
	}
	if got := tableNames(t, s); !reflect.DeepEqual(got, want) {
		t.Fatalf("tables = %v, want %v", got, want)
	}
	var version int
	if err := s.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != SchemaVersion {
		t.Fatalf("user_version = %d, want %d", version, SchemaVersion)
	}
	if err := s.Migrate(ctx); err != nil {
		t.Fatalf("second Migrate: %v", err)
	}
	if got := tableNames(t, s); !reflect.DeepEqual(got, want) {
		t.Fatalf("tables after second Migrate = %v, want %v", got, want)
	}
}

func TestExportSequenceRollbackAndIsolation(t *testing.T) {
	ctx := context.Background()
	s, _ := newMigratedTest(t)
	var got uint64
	publish := func(value uint64) error { got = value; return nil }
	for _, stream := range []string{"ci", "workspace", "proof"} {
		if err := s.ExportObservation(ctx, "a", stream, 0, 0, publish); err != nil || got != 1 {
			t.Fatalf("%s %d %v", stream, got, err)
		}
	}
	if err := s.ExportObservation(ctx, "a", "ci", 0, 1, publish); err == nil {
		t.Fatal("accepted stale sequence")
	}
	if err := s.ExportObservation(ctx, "a", "ci", 0, 7, func(uint64) error { return errors.New("publish failed") }); err == nil {
		t.Fatal("expected rollback")
	}
	if err := s.ExportObservation(ctx, "a", "ci", 0, 7, publish); err != nil || got != 7 {
		t.Fatalf("retry %d %v", got, err)
	}
	if err := s.ExportObservation(ctx, "a", "workspace", 9, 0, publish); err != nil || got != 10 {
		t.Fatalf("file ahead %d %v", got, err)
	}
}

func TestConnectionsUseWALAndBusyTimeout(t *testing.T) {
	ctx := context.Background()
	s, _ := newMigratedTest(t)

	var mode string
	if err := s.db.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&mode); err != nil {
		t.Fatal(err)
	}
	if !strings.EqualFold(mode, "wal") {
		t.Fatalf("journal_mode = %q, want wal", mode)
	}

	// Hold four connections at once so every one is a distinct pooled conn.
	conns := make([]*sql.Conn, 0, 4)
	for i := 0; i < 4; i++ {
		conn, err := s.db.Conn(ctx)
		if err != nil {
			t.Fatalf("conn %d: %v", i, err)
		}
		conns = append(conns, conn)
	}
	for i, conn := range conns {
		var timeout int
		if err := conn.QueryRowContext(ctx, "PRAGMA busy_timeout").Scan(&timeout); err != nil {
			t.Fatalf("conn %d busy_timeout: %v", i, err)
		}
		if timeout != 50 {
			t.Fatalf("conn %d busy_timeout = %d, want 50", i, timeout)
		}
		var fk, sync int
		if err := conn.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&fk); err != nil || fk != 1 {
			t.Fatalf("conn %d foreign_keys = %d, want 1: %v", i, fk, err)
		}
		if SQLiteDriver == "devcontext-sqlite3" {
			if err := conn.QueryRowContext(ctx, "PRAGMA synchronous").Scan(&sync); err != nil || sync != 2 {
				t.Fatalf("conn %d synchronous = %d, want FULL: %v", i, sync, err)
			}
			var pages int
			if err := conn.QueryRowContext(ctx, "PRAGMA wal_autocheckpoint").Scan(&pages); err != nil || pages != 512 {
				t.Fatalf("conn %d checkpoint pages = %d: %v", i, pages, err)
			}
		}
	}
	for _, conn := range conns {
		if err := conn.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRoundTripAllTablesAndReopen(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "devcontext.db")
	first := openTest(t, path)
	if err := first.Migrate(ctx); err != nil {
		t.Fatal(err)
	}

	t0 := time.Date(2026, 12, 20, 3, 4, 5, 123456789, time.UTC)
	wantRun := Run{
		ID: "run-1",
		Scope: domain.Scope{
			RepoID: "checkout", TaskID: "task-9", AttemptID: "attempt-2",
			BaseRevision: "base", WorkingRevision: "work", FailureRevision: "failure",
			RunID: "ci-run-7", JobID: "job-3", JobAttempt: "2",
			OperationID: "charge", TestID: "lock", Epoch: 8,
		},
		CreatedAt: t0,
		UpdatedAt: t0.Add(time.Second),
	}
	if err := first.PutRun(ctx, wantRun); err != nil {
		t.Fatal(err)
	}

	wantDecision := DecisionRecord{
		RunID: "run-1",
		Decision: domain.Decision{
			ID: "d70", RuleID: "payment.retry", RuleDigest: "sha256:rule",
			SnapshotDigest: "sha256:snapshot", PolicyVersion: "policy-v1",
			Revision: 3, Mode: domain.Suggest, Result: domain.Unknown,
			Action: domain.Caution, Reason: "missing_fact",
			Missing:      []string{"runtime.db_engine"},
			EvidenceRefs: []string{"review-41", "review-42"},
		},
		CreatedAt: t0,
	}
	if err := first.InsertDecision(ctx, wantDecision); err != nil {
		t.Fatal(err)
	}

	wantHead := FactHead{
		RunID: "run-1",
		Fact: domain.Fact{
			Class: domain.Workspace, Field: "runtime.db_engine", Stream: "workspace",
			Sequence: 9, OccurredAt: t0, ReceivedAt: t0.Add(time.Second),
			ExpiresAt: t0.Add(time.Hour), Value: "postgres",
			EvidenceRef: "review-41", DependencyDigest: "sha256:dep",
		},
		Conflict:  false,
		UpdatedAt: t0.Add(2 * time.Second),
	}
	if applied, err := first.PutFactHead(ctx, wantHead); err != nil || !applied {
		t.Fatalf("PutFactHead applied=%v err=%v", applied, err)
	}

	wantEvent := domain.Event{
		Version: 1, Repo: "checkout", Source: "dsh", EventID: "ev70",
		DecisionID: "d70", Kind: domain.Received, OccurredAt: t0,
		EvidenceRef: "review-41",
	}
	wantReceivedAt := t0.Add(3 * time.Second)
	if inserted, err := first.InsertEvent(ctx, wantEvent, wantReceivedAt); err != nil || !inserted {
		t.Fatalf("InsertEvent inserted=%v err=%v", inserted, err)
	}

	wantIndex := RuleIndex{
		RepoID: "checkout", Commit: strings.Repeat("a", 40), ParserVersion: "rules-v1",
		RulesetDigest: "sha256:rules",
		Rules: []RuleIndexEntry{{
			RuleID: "payment.retry", Revision: 3, RuleDigest: "sha256:rule",
			RuleJSON: `{"ID":"payment.retry"}`,
		}},
		IndexedAt: t0,
	}
	if err := first.ReplaceRuleIndex(ctx, wantIndex); err != nil {
		t.Fatal(err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}

	second := openTest(t, path)
	if err := second.Migrate(ctx); err != nil {
		t.Fatalf("Migrate after reopen: %v", err)
	}
	var mode string
	if err := second.db.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&mode); err != nil {
		t.Fatal(err)
	}
	if !strings.EqualFold(mode, "wal") {
		t.Fatalf("journal_mode after reopen = %q, want wal", mode)
	}

	gotRun, err := second.GetRun(ctx, "run-1")
	if err != nil {
		t.Fatal(err)
	}
	if gotRun.ID != wantRun.ID || gotRun.Scope != wantRun.Scope ||
		!gotRun.CreatedAt.Equal(wantRun.CreatedAt) || !gotRun.UpdatedAt.Equal(wantRun.UpdatedAt) {
		t.Fatalf("run after reopen = %+v, want %+v", gotRun, wantRun)
	}

	gotDecision, err := second.GetDecision(ctx, "d70")
	if err != nil {
		t.Fatal(err)
	}
	if gotDecision.RunID != wantDecision.RunID ||
		!reflect.DeepEqual(gotDecision.Decision, wantDecision.Decision) ||
		!gotDecision.CreatedAt.Equal(wantDecision.CreatedAt) {
		t.Fatalf("decision after reopen = %+v, want %+v", gotDecision, wantDecision)
	}

	gotHead, err := second.GetFactHead(ctx, "run-1", "runtime.db_engine", "workspace")
	if err != nil {
		t.Fatal(err)
	}
	wantFact := wantHead.Fact
	wantFact.Scope = wantRun.Scope
	if gotHead.RunID != wantHead.RunID || gotHead.Conflict != wantHead.Conflict ||
		!reflect.DeepEqual(gotHead.Fact, wantFact) || !gotHead.UpdatedAt.Equal(wantHead.UpdatedAt) {
		t.Fatalf("fact head after reopen = %+v, want %+v", gotHead, FactHead{
			RunID: wantHead.RunID, Fact: wantFact, Conflict: wantHead.Conflict, UpdatedAt: wantHead.UpdatedAt,
		})
	}

	gotEvent, err := second.GetEvent(ctx, "checkout", "dsh", "ev70")
	if err != nil {
		t.Fatal(err)
	}
	if gotEvent.Event.Version != wantEvent.Version ||
		!reflect.DeepEqual(gotEvent.Event, wantEvent) ||
		!gotEvent.ReceivedAt.Equal(wantReceivedAt) {
		t.Fatalf("event after reopen = %+v, want event=%+v received=%v", gotEvent, wantEvent, wantReceivedAt)
	}

	gotIndex, ok, err := second.GetRuleIndex(ctx, "checkout", strings.Repeat("a", 40), "rules-v1")
	if err != nil || !ok {
		t.Fatalf("GetRuleIndex ok=%v err=%v", ok, err)
	}
	if gotIndex.RulesetDigest != wantIndex.RulesetDigest ||
		!reflect.DeepEqual(gotIndex.Rules, wantIndex.Rules) ||
		!gotIndex.IndexedAt.Equal(wantIndex.IndexedAt) {
		t.Fatalf("rule index after reopen = %+v, want %+v", gotIndex, wantIndex)
	}
}

func TestStaleFactHeadAndDuplicateEventAreIgnored(t *testing.T) {
	ctx := context.Background()
	s, _ := newMigratedTest(t)
	if err := s.PutRun(ctx, Run{ID: "run-1", Scope: domain.Scope{RepoID: "checkout"}}); err != nil {
		t.Fatal(err)
	}
	base := FactHead{
		RunID: "run-1",
		Fact: domain.Fact{
			Class: domain.Workspace, Field: "runtime.db_engine", Stream: "workspace",
			Sequence: 9, Value: "postgres",
		},
	}
	if applied, err := s.PutFactHead(ctx, base); err != nil || !applied {
		t.Fatalf("initial PutFactHead applied=%v err=%v", applied, err)
	}
	stale := base
	stale.Fact.Sequence = 7
	stale.Fact.Value = "mysql"
	if applied, err := s.PutFactHead(ctx, stale); err != nil || applied {
		t.Fatalf("stale PutFactHead applied=%v err=%v", applied, err)
	}
	head, err := s.GetFactHead(ctx, "run-1", "runtime.db_engine", "workspace")
	if err != nil {
		t.Fatal(err)
	}
	if head.Fact.Sequence != 9 || head.Fact.Value != "postgres" {
		t.Fatalf("fact head regressed: %+v", head.Fact)
	}

	event := domain.Event{
		Version: 1, Repo: "checkout", Source: "dsh", EventID: "ev70",
		DecisionID: "d70", Kind: domain.Received,
	}
	if inserted, err := s.InsertEvent(ctx, event, time.Time{}); err != nil || !inserted {
		t.Fatalf("first InsertEvent inserted=%v err=%v", inserted, err)
	}
	if inserted, err := s.InsertEvent(ctx, event, time.Time{}); err != nil || inserted {
		t.Fatalf("duplicate InsertEvent inserted=%v err=%v", inserted, err)
	}
	var count int
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM event").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("event count = %d, want 1", count)
	}
}

func TestWriteLockBusySkipsAndRecovers(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "devcontext.db")
	holder := openTest(t, path)
	if err := holder.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := holder.PutRun(ctx, Run{ID: "run-1", Scope: domain.Scope{RepoID: "checkout"}}); err != nil {
		t.Fatal(err)
	}
	rec := &diagRecorder{}
	waiter := openTest(t, path, WithDiagnostics(rec.add))
	if err := waiter.Migrate(ctx); err != nil {
		t.Fatal(err)
	}

	held, err := holder.db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := held.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		t.Fatalf("BEGIN IMMEDIATE: %v", err)
	}
	t.Cleanup(func() {
		_, _ = held.ExecContext(context.Background(), "ROLLBACK")
		_ = held.Close()
	})

	commit := strings.Repeat("a", 40)
	event := domain.Event{
		Version: 1, Repo: "checkout", Source: "dsh", EventID: "blocked-event",
		DecisionID: "blocked-decision", Kind: domain.Received,
	}
	writes := []struct {
		name string
		op   string
		run  func() error
	}{
		{
			name: "run", op: "put_run",
			run: func() error {
				return waiter.PutRun(ctx, Run{ID: "blocked-run", Scope: domain.Scope{RepoID: "checkout"}})
			},
		},
		{
			name: "decision", op: "insert_decision",
			run: func() error {
				return waiter.InsertDecision(ctx, DecisionRecord{
					RunID: "run-1",
					Decision: domain.Decision{
						ID: "blocked-decision", RuleID: "payment.retry",
						Mode: domain.Suggest, Result: domain.Unknown, Action: domain.Caution,
						Missing: []string{"runtime.db_engine"},
					},
				})
			},
		},
		{
			name: "fact_head", op: "put_fact_head",
			run: func() error {
				_, err := waiter.PutFactHead(ctx, FactHead{
					RunID: "run-1",
					Fact: domain.Fact{
						Class: domain.Workspace, Field: "runtime.db_engine", Stream: "workspace",
						Sequence: 1, Value: "postgres",
					},
				})
				return err
			},
		},
		{
			name: "event", op: "insert_event",
			run: func() error {
				_, err := waiter.InsertEvent(ctx, event, time.Time{})
				return err
			},
		},
		{
			name: "rule_index", op: "replace_rule_index",
			run: func() error {
				return waiter.ReplaceRuleIndex(ctx, RuleIndex{
					RepoID: "checkout", Commit: commit, ParserVersion: "rules-v1",
					RulesetDigest: "sha256:rules",
					Rules: []RuleIndexEntry{{
						RuleID: "payment.retry", Revision: 3,
						RuleDigest: "sha256:rule", RuleJSON: `{}`,
					}},
				})
			},
		},
	}

	for _, write := range writes {
		start := time.Now()
		err := write.run()
		elapsed := time.Since(start)
		if !errors.Is(err, ErrBusy) {
			t.Fatalf("%s: err = %v, want ErrBusy", write.name, err)
		}
		if elapsed < 25*time.Millisecond || elapsed > 2*time.Second {
			t.Fatalf("%s: busy wait = %v, want about 50 ms", write.name, elapsed)
		}
		t.Logf("%s returned ErrBusy after %v", write.name, elapsed)
	}

	for _, table := range []string{"run", "decision", "fact_head", "event", "rule_index"} {
		var count int
		if err := waiter.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+table).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if table == "run" {
			if count != 1 {
				t.Fatalf("run rows after busy = %d, want only the seeded row", count)
			}
		} else if count != 0 {
			t.Fatalf("%s rows after busy = %d, want 0", table, count)
		}
	}
	diags := rec.all()
	if len(diags) != len(writes) {
		t.Fatalf("diagnostics = %d, want %d: %+v", len(diags), len(writes), diags)
	}
	for i, d := range diags {
		if d.Operation != writes[i].op || d.Code != sqliteBusy || d.Waited <= 0 {
			t.Fatalf("diagnostic %d = %+v, want op=%s code=%d positive wait", i, d, writes[i].op, sqliteBusy)
		}
	}
	allDiagnostics := fmt.Sprintf("%+v", diags)
	for _, secret := range []string{"blocked-run", "blocked-decision", "postgres", "payment.retry", commit} {
		if strings.Contains(allDiagnostics, secret) {
			t.Fatalf("diagnostic leaked record content %q: %s", secret, allDiagnostics)
		}
	}

	if _, err := held.ExecContext(ctx, "ROLLBACK"); err != nil {
		t.Fatalf("ROLLBACK: %v", err)
	}
	if err := held.Close(); err != nil {
		t.Fatal(err)
	}
	for _, write := range writes {
		if err := write.run(); err != nil {
			t.Fatalf("%s after lock release: %v", write.name, err)
		}
	}
	if _, err := waiter.GetRun(ctx, "blocked-run"); err != nil {
		t.Fatalf("run after retry: %v", err)
	}
	if _, err := waiter.GetDecision(ctx, "blocked-decision"); err != nil {
		t.Fatalf("decision after retry: %v", err)
	}
	if _, err := waiter.GetFactHead(ctx, "run-1", "runtime.db_engine", "workspace"); err != nil {
		t.Fatalf("fact after retry: %v", err)
	}
	if _, err := waiter.GetEvent(ctx, "checkout", "dsh", "blocked-event"); err != nil {
		t.Fatalf("event after retry: %v", err)
	}
	if _, ok, err := waiter.GetRuleIndex(ctx, "checkout", commit, "rules-v1"); err != nil || !ok {
		t.Fatalf("rule index after retry: ok=%v err=%v", ok, err)
	}
	if got := len(rec.all()); got != len(writes) {
		t.Fatalf("diagnostics after successful retry = %d, want %d", got, len(writes))
	}
}

func TestMigrationBusyLeavesNoPartialSchema(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "devcontext.db")
	holder := openTest(t, path)
	rec := &diagRecorder{}
	waiter := openTest(t, path, WithDiagnostics(rec.add))

	held, err := holder.db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := held.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		t.Fatalf("BEGIN IMMEDIATE: %v", err)
	}
	t.Cleanup(func() {
		_, _ = held.ExecContext(context.Background(), "ROLLBACK")
		_ = held.Close()
	})

	start := time.Now()
	err = waiter.Migrate(ctx)
	elapsed := time.Since(start)
	if !errors.Is(err, ErrBusy) {
		t.Fatalf("Migrate under lock: err=%v, want ErrBusy", err)
	}
	if elapsed < 25*time.Millisecond || elapsed > 2*time.Second {
		t.Fatalf("migration busy wait = %v, want about 50 ms", elapsed)
	}
	if got := tableNames(t, waiter); len(got) != 0 {
		t.Fatalf("partial schema left behind: %v", got)
	}
	diags := rec.all()
	if len(diags) != 1 || diags[0].Operation != "migrate" || diags[0].Table != "schema" {
		t.Fatalf("migration diagnostics = %+v", diags)
	}

	if _, err := held.ExecContext(ctx, "ROLLBACK"); err != nil {
		t.Fatal(err)
	}
	if err := held.Close(); err != nil {
		t.Fatal(err)
	}
	if err := waiter.Migrate(ctx); err != nil {
		t.Fatalf("Migrate after release: %v", err)
	}
	if got := tableNames(t, waiter); len(got) != 12 {
		t.Fatalf("tables after retry = %v, want twelve tables", got)
	}
}

func TestRuleIndexWritesCompleteChunksAndTail(t *testing.T) {
	ctx := context.Background()
	db, _ := newMigratedTest(t)
	want := RuleIndex{RepoID: "checkout", Commit: "pin", ParserVersion: "v1", RulesetDigest: "set"}
	for i := 0; i < 201; i++ {
		id := fmt.Sprintf("rule.%03d", i)
		want.Rules = append(want.Rules, RuleIndexEntry{RuleID: id, Revision: uint64(i + 1), RuleDigest: "digest-" + id, RuleJSON: fmt.Sprintf(`{"id":%q}`, id)})
	}
	if err := db.ReplaceRuleIndex(ctx, want); err != nil {
		t.Fatal(err)
	}
	got, ok, err := db.GetRuleIndex(ctx, "checkout", "pin", "v1")
	if err != nil || !ok || got.RulesetDigest != "set" || !reflect.DeepEqual(got.Rules, want.Rules) {
		t.Fatalf("index length %d, ok=%v, err=%v", len(got.Rules), ok, err)
	}
}

func TestRuleIndexReplaceAndCorruptDigestDetection(t *testing.T) {
	ctx := context.Background()
	s, _ := newMigratedTest(t)
	commit := strings.Repeat("b", 40)
	first := RuleIndex{
		RepoID: "checkout", Commit: commit, ParserVersion: "rules-v1",
		RulesetDigest: "sha256:first",
		Rules: []RuleIndexEntry{
			{RuleID: "a.rule", Revision: 1, RuleDigest: "sha256:a", RuleJSON: `{"ID":"a.rule"}`},
			{RuleID: "b.rule", Revision: 2, RuleDigest: "sha256:b", RuleJSON: `{"ID":"b.rule"}`},
		},
	}
	if err := s.ReplaceRuleIndex(ctx, first); err != nil {
		t.Fatal(err)
	}
	got, ok, err := s.GetRuleIndex(ctx, "checkout", commit, "rules-v1")
	if err != nil || !ok || len(got.Rules) != 2 {
		t.Fatalf("first index ok=%v err=%v len=%d", ok, err, len(got.Rules))
	}
	second := RuleIndex{
		RepoID: "checkout", Commit: commit, ParserVersion: "rules-v1",
		RulesetDigest: "sha256:second",
		Rules: []RuleIndexEntry{
			{RuleID: "c.rule", Revision: 3, RuleDigest: "sha256:c", RuleJSON: `{"ID":"c.rule"}`},
			{RuleID: "d.rule", Revision: 4, RuleDigest: "sha256:d", RuleJSON: `{"ID":"d.rule"}`},
		},
	}
	if err := s.ReplaceRuleIndex(ctx, second); err != nil {
		t.Fatal(err)
	}
	got, ok, err = s.GetRuleIndex(ctx, "checkout", commit, "rules-v1")
	if err != nil || !ok || got.RulesetDigest != "sha256:second" || len(got.Rules) != 2 {
		t.Fatalf("replaced index ok=%v err=%v got=%+v", ok, err, got)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE rule_index SET ruleset_digest = 'sha256:other' WHERE rule_id = 'c.rule'`); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.GetRuleIndex(ctx, "checkout", commit, "rules-v1"); !errors.Is(err, ErrIndexCorrupt) {
		t.Fatalf("mixed digest error = %v, want ErrIndexCorrupt", err)
	}
	bad := RuleIndex{
		RepoID: "checkout", Commit: commit, ParserVersion: "rules-v1",
		RulesetDigest: "sha256:bad",
		Rules: []RuleIndexEntry{
			{RuleID: "dup", Revision: 1, RuleDigest: "a", RuleJSON: `{}`},
			{RuleID: "dup", Revision: 2, RuleDigest: "b", RuleJSON: `{}`},
		},
	}
	if err := s.ReplaceRuleIndex(ctx, bad); err == nil {
		t.Fatal("ReplaceRuleIndex accepted duplicate rule ids")
	}
	if _, _, err := s.GetRuleIndex(ctx, "checkout", commit, "rules-v1"); !errors.Is(err, ErrIndexCorrupt) {
		t.Fatalf("failed replace changed existing index: err=%v", err)
	}
}
