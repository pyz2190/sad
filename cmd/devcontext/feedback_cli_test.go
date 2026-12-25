package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pyz2190/sad/internal/domain"
	"github.com/pyz2190/sad/internal/store"
)

func TestFeedbackReplayPreviewAndConfirmCLI(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	root := t.TempDir()
	t.Setenv("DEVCONTEXT_HOME", home)
	t.Setenv("DEVCONTEXT_DEMO", "")
	t.Setenv("DEVCONTEXT_DEMO_NOW", "")
	fixture, err := os.ReadFile(filepath.Join("..", "..", "testdata", "payment", "C48.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	wantC48 := strings.TrimSpace(string(fixture))
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(cwd)

	now := time.Now().UTC().Truncate(time.Second)
	commit := strings.Repeat("a", 40)
	trust := store.TrustPolicy{
		Version: store.TrustConfigVersion,
		Repositories: []store.TrustedRepository{{
			RepoID: "checkout", Root: root, Branch: "main", Commit: commit,
			SyncedAt: now.Add(-time.Hour),
		}},
	}
	rawTrust, err := json.Marshal(trust)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "trust.json"), rawTrust, 0o600); err != nil {
		t.Fatal(err)
	}
	state, err := store.Open(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	if err := state.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := state.PutRun(ctx, store.Run{ID: "run-1", Scope: domain.Scope{
		RepoID: "checkout", TaskID: "dsh/t9", AttemptID: "2",
		BaseRevision: commit, OperationID: "charge", TestID: "lock", Epoch: 8,
	}}); err != nil {
		t.Fatal(err)
	}
	if err := state.InsertDecision(ctx, store.DecisionRecord{
		RunID: "run-1", CreatedAt: now.Add(-2 * time.Minute),
		Decision: domain.Decision{
			ID: "d-1", RuleID: "payment.retry", Revision: 3,
			Mode: domain.Suggest, Result: domain.True, Action: domain.Apply,
			Missing: []string{}, EvidenceRefs: []string{},
		},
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
	if err := state.Close(); err != nil {
		t.Fatal(err)
	}

	call := func(args []string, body string) ([]byte, error) {
		var out bytes.Buffer
		err := run(args, strings.NewReader(body), &out)
		return out.Bytes(), err
	}
	event := domain.Event{
		Version: 1, Repo: "checkout", Source: "dsh", EventID: "ev-replay",
		DecisionID: "d-1", Kind: domain.Adopted, OccurredAt: now.Add(-time.Second),
	}
	rawEvent, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	out, err := call([]string{"feedback", "--json", "--replay"}, string(rawEvent))
	if err != nil || strings.TrimSpace(string(out)) != `{"inserted":true}` {
		t.Fatalf("replay feedback out=%s err=%v", out, err)
	}
	out, err = call([]string{"feedback", "--preview", "--decision", "d-1"}, "")
	if err != nil || strings.TrimSpace(string(out)) != wantC48 {
		t.Fatalf("preview out=%s err=%v", out, err)
	}
	exportPath := filepath.Join(t.TempDir(), "C48.jsonl")
	if _, err := call([]string{"feedback", "--confirm", "--decision", "d-1", "--out", exportPath}, ""); err != nil {
		t.Fatal(err)
	}
	exported, err := os.ReadFile(exportPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(exported) != wantC48+"\n" {
		t.Fatalf("exported=%q want=%q", exported, wantC48+"\n")
	}
}
