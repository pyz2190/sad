package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/pyz2190/sad/internal/domain"
)

const helperEnv = "DEVCONTEXT_STORE_TEST_HELPER"

// TestHelperProcess is re-executed as a separate short-lived process by the
// cross-process test. It is a no-op during normal go test runs.
func TestHelperProcess(t *testing.T) {
	if os.Getenv(helperEnv) != "1" {
		return
	}
	if err := runHelperProcess(); err != nil {
		fmt.Fprintln(os.Stderr, "store helper:", err)
		os.Exit(1)
	}
	os.Exit(0)
}

func runHelperProcess() error {
	ctx := context.Background()
	path := os.Getenv("DEVCONTEXT_STORE_TEST_PATH")
	action := os.Getenv("DEVCONTEXT_STORE_TEST_ACTION")
	s, err := Open(ctx, path)
	if err != nil {
		return err
	}
	defer s.Close()

	switch action {
	case "write-all":
		if err := s.Migrate(ctx); err != nil {
			return err
		}
		if err := s.PutRun(ctx, Run{
			ID:    "child-run",
			Scope: domain.Scope{RepoID: "checkout", TaskID: "child-task", AttemptID: "child-attempt"},
		}); err != nil {
			return err
		}
		if err := s.InsertDecision(ctx, DecisionRecord{
			RunID: "child-run",
			Decision: domain.Decision{
				ID: "child-decision", RuleID: "payment.retry", Revision: 3,
				Mode: domain.Suggest, Result: domain.True, Action: domain.Apply,
				Missing: []string{}, EvidenceRefs: []string{},
			},
		}); err != nil {
			return err
		}
		if _, err := s.PutFactHead(ctx, FactHead{
			RunID: "child-run",
			Fact: domain.Fact{
				Class: domain.Verification, Field: "runtime.db_engine", Stream: "workspace",
				Sequence: 11, Value: "postgres",
			},
		}); err != nil {
			return err
		}
		if _, err := s.InsertEvent(ctx, domain.Event{
			Version: 1, Repo: "checkout", Source: "dsh", EventID: "child-event",
			DecisionID: "child-decision", Kind: domain.Received, OccurredAt: time.Now().UTC(),
		}, time.Time{}); err != nil {
			return err
		}
		return s.ReplaceRuleIndex(ctx, RuleIndex{
			RepoID: "checkout", Commit: strings.Repeat("d", 40), ParserVersion: "rules-v1",
			RulesetDigest: "sha256:child",
			Rules: []RuleIndexEntry{{
				RuleID: "payment.retry", Revision: 3,
				RuleDigest: "sha256:rule", RuleJSON: `{}`,
			}},
		})
	case "try-run":
		err := s.PutRun(ctx, Run{ID: "after-lock", Scope: domain.Scope{RepoID: "checkout"}})
		if !errors.Is(err, ErrBusy) {
			return fmt.Errorf("PutRun under lock: err=%v, want ErrBusy", err)
		}
		return nil
	case "write-run":
		return s.PutRun(ctx, Run{ID: "after-lock", Scope: domain.Scope{RepoID: "checkout"}})
	default:
		return fmt.Errorf("unknown helper action %q", action)
	}
}

func runStoreHelper(t *testing.T, path, action string) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperProcess$")
	cmd.Env = append(os.Environ(),
		helperEnv+"=1",
		"DEVCONTEXT_STORE_TEST_PATH="+path,
		"DEVCONTEXT_STORE_TEST_ACTION="+action,
	)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("helper %s: %v\n%s", action, err, output)
	}
}

func TestCrossProcessWritesAndBusyRecovery(t *testing.T) {
	ctx := context.Background()
	s, path := newMigratedTest(t)

	runStoreHelper(t, path, "write-all")
	if run, err := s.GetRun(ctx, "child-run"); err != nil || run.Scope.TaskID != "child-task" {
		t.Fatalf("run written by child process: run=%+v err=%v", run, err)
	}
	if decision, err := s.GetDecision(ctx, "child-decision"); err != nil ||
		decision.RunID != "child-run" || decision.Decision.Action != domain.Apply {
		t.Fatalf("decision written by child process: %+v err=%v", decision, err)
	}
	if head, err := s.GetFactHead(ctx, "child-run", "runtime.db_engine", "workspace"); err != nil ||
		head.Fact.Sequence != 11 || head.Fact.Value != "postgres" {
		t.Fatalf("fact written by child process: %+v err=%v", head, err)
	}
	if event, err := s.GetEvent(ctx, "checkout", "dsh", "child-event"); err != nil ||
		event.Event.DecisionID != "child-decision" {
		t.Fatalf("event written by child process: %+v err=%v", event, err)
	}
	if index, ok, err := s.GetRuleIndex(ctx, "checkout", strings.Repeat("d", 40), "rules-v1"); err != nil ||
		!ok || index.RulesetDigest != "sha256:child" {
		t.Fatalf("rule index written by child process: ok=%v err=%v index=%+v", ok, err, index)
	}

	conn, err := s.db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		t.Fatalf("BEGIN IMMEDIATE: %v", err)
	}
	t.Cleanup(func() {
		_, _ = conn.ExecContext(context.Background(), "ROLLBACK")
		_ = conn.Close()
	})

	// The child process has its own connections and its own 50 ms busy timeout.
	runStoreHelper(t, path, "try-run")
	if _, err := s.GetRun(ctx, "after-lock"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("busy child write left a row: err=%v", err)
	}
	if _, err := conn.ExecContext(ctx, "ROLLBACK"); err != nil {
		t.Fatal(err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}

	runStoreHelper(t, path, "write-run")
	if _, err := s.GetRun(ctx, "after-lock"); err != nil {
		t.Fatalf("child write after lock release: %v", err)
	}
}
