package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pyz2190/sad/internal/builder"
	"github.com/pyz2190/sad/internal/domain"
	"github.com/pyz2190/sad/internal/providers"
	"github.com/pyz2190/sad/internal/store"
)

func TestCheckoutLifecycle(t *testing.T) {
	home := t.TempDir()
	root := t.TempDir()
	t.Setenv("DEVCONTEXT_HOME", home)
	t.Setenv("DEVCONTEXT_DEMO", "")
	t.Setenv("DEVCONTEXT_DEMO_NOW", "")
	for _, name := range []string{".devcontext/rules.json", "go.mod", "service/payment/charge.go", "rules-evidence.md"} {
		raw, err := os.ReadFile(filepath.Join("../../testdata/checkout/fixture", name))
		if err != nil {
			t.Fatal(err)
		}
		dst := filepath.Join(root, name)
		if err = os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(dst, raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(cwd)
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		b, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s %v", b, err)
		}
		return strings.TrimSpace(string(b))
	}
	git("init", "-q", "-b", "main")
	git("add", ".")
	git("-c", "user.name=Fixture", "-c", "user.email=fixture@example.com", "-c", "commit.gpgsign=false", "commit", "-qm", "test")
	commit := git("rev-parse", "HEAD")
	now := time.Now().UTC().Truncate(time.Second)
	write := func(path string, data any) {
		b, err := json.Marshal(data)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(home, path), b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	req := domain.PrepareRequest{Version: 1, Request: "r7", Repo: "checkout", Task: "t9", Host: "dsh", Attempt: 1, Epoch: 8, Operation: "charge", Test: "lock", Stage: "fix_ci", Mode: domain.Suggest, FailureRef: "failed"}
	call := func(args string) []byte {
		t.Helper()
		raw, _ := json.Marshal(req)
		var out bytes.Buffer
		if err := run(strings.Fields(args), bytes.NewReader(raw), &out); err != nil {
			t.Fatal(args, err)
		}
		return out.Bytes()
	}
	call("init")
	call("doctor --host dsh")
	trust := store.TrustPolicy{Version: 1, Repositories: []store.TrustedRepository{{RepoID: "checkout", Root: root, Branch: "main", Commit: commit, SyncedAt: now}}}
	write("trust.json", trust)
	call("sync --repo checkout")
	paths := []string{"service/payment/charge.go", "go.mod"}
	sum, err := builder.DependencyDigest(root, "charge", "lock", paths)
	if err != nil {
		t.Fatal(err)
	}
	safe := true
	cfg := settings{V: 1, Mode: domain.Suggest, ProjectMode: domain.Suggest, Observation: builder.Local{Repo: "checkout", Commit: commit, FailureRef: "failed", FailureRevision: commit, Run: "7", Job: "integration-test", JobAttempt: "2", Path: paths[0], Stage: "fix_ci", Operation: "charge", Test: "lock", Code: "flaky_db_lock", Stack: "retry_transaction", Historical: "postgres", Safe: &safe, Proof: sum, ObservedAt: now, ExpiresAt: now.Add(2 * time.Hour)}}
	expect := func(seq uint64, db, cmd string, action domain.Action) domain.Item {
		t.Helper()
		cfg.Observation.Current = db
		cfg.Observation.Sequence = seq
		write("context.json", cfg)
		raw := call(cmd)
		var res domain.PrepareResponse
		if err := json.Unmarshal(raw, &res); err != nil {
			t.Fatal(err)
		}
		if res.Items == nil || res.Request != req.Request || res.Epoch != req.Epoch {
			t.Fatalf("bad response %s", raw)
		}
		if action == domain.Abstain {
			if len(res.Items) != 0 || bytes.Contains(raw, []byte("重试")) || bytes.Contains(raw, []byte("锁竞争回归测试")) {
				t.Fatalf("must be silent %s", raw)
			}
			return domain.Item{}
		}
		if len(res.Items) != 1 || res.Items[0].RuleID != "payment.retry" || res.Items[0].Action != action || strings.Contains(res.Items[0].Text, "FORGED") {
			t.Fatalf("expected %s got %s", action, raw)
		}
		return res.Items[0]
	}
	const prep = "prepare --json"
	const query = "query --json --rule payment.retry"
	if err := os.WriteFile(".devcontext/rules.json", []byte("FORGED"), 0600); err != nil {
		t.Fatal(err)
	}
	ask := expect(8, "", prep, domain.Caution)
	if len(ask.Missing) != 1 || ask.Missing[0] != "runtime.db_engine" {
		t.Fatal(ask)
	}
	applied := expect(9, "postgres", prep, domain.Apply)
	checkDecisionAccess := func(want bool) {
		t.Helper()
		p, _, err := localTrust(home)
		if err != nil {
			t.Fatal(err)
		}
		g, err := openGate(context.Background(), home, p)
		if err != nil {
			t.Fatal(err)
		}
		defer g.State.Close()
		if allowDecision(context.Background(), g, applied.DecisionID) != want || allowDecision(context.Background(), g, "unknown-id") {
			t.Fatalf("decision access: want %v for this project only", want)
		}
	}
	checkDecisionAccess(true)
	event := domain.Event{Version: 1, Repo: "checkout", Source: "dsh", EventID: "receipt", Kind: domain.Received, DecisionID: applied.DecisionID, OccurredAt: time.Now().UTC()}
	receipt := func(want string) {
		t.Helper()
		data, _ := json.Marshal(event)
		var reply bytes.Buffer
		err := run([]string{"feedback", "--json"}, bytes.NewReader(data), &reply)
		if (want == "") != (err != nil) || strings.TrimSpace(reply.String()) != want {
			t.Fatalf("feedback: %s %v", reply.String(), err)
		}
	}
	receipt(`{"inserted":true}`)
	receipt(`{"inserted":false}`)
	event.Source = "codex"
	receipt("")
	event.Source = "dsh"
	event.Kind = domain.Delivered
	receipt("")
	expect(9, "postgres", prep, domain.Abstain)
	detail := expect(9, "postgres", query, domain.Apply)
	event.Kind = domain.Received
	event.DecisionID = detail.DecisionID
	event.OccurredAt = time.Now().UTC()
	receipt("")
	expect(9, "postgres", "query --json", domain.Apply)
	trust.Repositories[0].RepoID = "different"
	write("trust.json", trust)
	checkDecisionAccess(false)
	expect(9, "postgres", query, domain.Abstain)
	trust.Repositories[0].RepoID = "checkout"
	write("trust.json", trust)
	expect(7, "postgres", query, domain.Abstain)
	expect(10, "mysql", prep, domain.Abstain)
	db, err := store.Open(context.Background(), filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	invalidation, err := db.GetEvent(context.Background(), "checkout", "engine", "invalid-"+applied.DecisionID)
	db.Close()
	if err != nil || invalidation.Event.Kind != domain.Invalidated {
		t.Fatalf("missing invalidation %v", err)
	}
	expect(10, "postgres", query, domain.Abstain)
	expect(10, "mysql", query, domain.Abstain)
	cfg.ProjectMode = domain.Observe
	expect(11, "postgres", prep, domain.Abstain)
	cfg.ProjectMode = domain.Suggest
	expect(11, "postgres", prep, domain.Apply)
	expect(12, "postgres", prep, domain.Abstain)
	// Use independent source files, with unrelated sequence numbers, in
	// the same SQLite database as the original single-export replay.
	write("context.json", settings{V: 1, Mode: domain.Suggest, ProjectMode: domain.Suggest, Collect: true})
	ci := providers.CIObservation{Version: 1, Repo: "checkout", FailureRef: "failed", FailureRevision: commit,
		RunID: "7", JobID: "integration-test", JobAttempt: "2", Operation: "charge", Test: "lock",
		ErrorCode: "flaky_db_lock", StackTag: "retry_transaction", DBEngine: "postgres", Sequence: 3, ObservedAt: now, ExpiresAt: now.Add(time.Hour)}
	proof := providers.ProofObservation{Version: 1, Repo: "checkout", Operation: "charge", Test: "lock", Digest: sum,
		RetrySafe: &safe, Sequence: 4, ObservedAt: now, ExpiresAt: now.Add(time.Hour)}
	write("ci.json", ci)
	write("proof.json", proof)
	checkScene := func(seq uint64, engine, command string, want domain.Action, gap string) {
		t.Helper()
		write("workspace.json", providers.WorkspaceObservation{Version: 1, Repo: "checkout", Operation: "charge", Test: "lock",
			Path: paths[0], Stage: "fix_ci", RuntimeDBEngine: engine, Sequence: seq, ObservedAt: now, ExpiresAt: now.Add(time.Hour)})
		raw := call(command)
		var res domain.PrepareResponse
		if err := json.Unmarshal(raw, &res); err != nil || res.Items == nil {
			t.Fatalf("bad response %s", raw)
		}
		if want == domain.Abstain {
			if len(res.Items) != 0 || bytes.Contains(raw, []byte("重试")) || bytes.Contains(raw, []byte("锁竞争回归测试")) {
				t.Fatalf("expected silence %s", raw)
			}
			return
		}
		if len(res.Items) != 1 || res.Items[0].RuleID != "payment.retry" || res.Items[0].Action != want || strings.Join(res.Items[0].Missing, ",") != gap {
			t.Fatalf("seq=%d expected %s %s, got %s", seq, want, gap, raw)
		}
	}
	checkScene(8, "", prep, domain.Caution, "runtime.db_engine")
	checkScene(9, "postgres", prep, domain.Apply, "")
	checkScene(10, "postgres", prep, domain.Abstain, "")
	checkScene(11, "", query, domain.Caution, "runtime.db_engine")
	checkScene(12, "mysql", prep, domain.Abstain, "")
	checkScene(7, "postgres", query, domain.Abstain, "")
	checkScene(12, "postgres", query, domain.Abstain, "")
	checkScene(13, "postgres", query, domain.Apply, "")
	req.FailureRef = "unrelated"
	checkScene(13, "postgres", query, domain.Abstain, "")
	req.FailureRef = "failed"
	if err := os.Remove(filepath.Join(home, "proof.json")); err != nil {
		t.Fatal(err)
	}
	checkScene(13, "postgres", query, domain.Caution, "retry_safe")
	write("proof.json", proof)
	if err := os.WriteFile(paths[0], []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	checkScene(14, "postgres", query, domain.Caution, "retry_safe")
	if got := expect(12, "postgres", query, domain.Caution); got.Missing[0] != "retry_safe" {
		t.Fatal(got)
	}
	db, err = store.Open(context.Background(), filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	if err = db.SetPaused(context.Background(), "checkout", true); err != nil {
		t.Fatal(err)
	}
	db.Close()
	checkDecisionAccess(false)
	expect(13, "postgres", query, domain.Abstain)
	req.Repo = "other"
	expect(14, "postgres", query, domain.Abstain)
}
