package providers

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pyz2190/sad/internal/domain"
	"github.com/pyz2190/sad/internal/store"
)

func TestObservationMustBeOutsideWorktree(t *testing.T) {
	root := t.TempDir()
	local := filepath.Join(root, ".devcontext")
	if err := os.Mkdir(local, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(local, "proof.json")
	if err := os.WriteFile(file, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"", "proof.json", file} {
		if externalFile(root, path) == nil {
			t.Fatalf("accepted %q", path)
		}
	}
	link := filepath.Join(t.TempDir(), "linked")
	if os.Symlink(local, link) == nil && externalFile(root, filepath.Join(link, "proof.json")) == nil {
		t.Fatal("linked repository directory was trusted")
	}
}

func providerScope() domain.Scope {
	return domain.Scope{
		RepoID: "checkout", TaskID: "dsh/task-9", AttemptID: "2",
		BaseRevision: strings.Repeat("a", 40), WorkingRevision: "work-v1",
		OperationID: "charge", TestID: "lock", Epoch: 8,
	}
}

func providerTime() time.Time {
	return time.Date(2026, 12, 20, 3, 0, 0, 0, time.UTC)
}

func boolPointer(value bool) *bool { return &value }

func writeJSONFile(t *testing.T, path string, value any) {
	t.Helper()
	raw, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeTextFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func openProviderStore(t *testing.T, path string) *store.Store {
	t.Helper()
	ctx := context.Background()
	s, err := store.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	return s
}

func newProviderStore(t *testing.T) (*store.Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "state.db")
	return openProviderStore(t, path), path
}

func findFact(facts []domain.Fact, field string) *domain.Fact {
	for i := range facts {
		if facts[i].Field == field {
			return &facts[i]
		}
	}
	return nil
}

func mustFact(t *testing.T, facts []domain.Fact, field string) domain.Fact {
	t.Helper()
	fact := findFact(facts, field)
	if fact == nil {
		t.Fatalf("missing fact %q in %+v", field, facts)
	}
	return *fact
}

func providerFixture(t *testing.T) (root, ciPath, workspacePath, proofPath string, watch []string, digest string) {
	t.Helper()
	root = t.TempDir()
	watch = []string{"service/payment/charge.go", "go.mod"}
	writeTextFile(t, filepath.Join(root, "service", "payment", "charge.go"), "package payment\n")
	writeTextFile(t, filepath.Join(root, "go.mod"), "module checkout\n")
	var err error
	digest, err = DependencyDigest(root, "charge", "lock", watch)
	if err != nil {
		t.Fatal(err)
	}
	ciPath = filepath.Join(t.TempDir(), "ci.json")
	workspacePath = filepath.Join(t.TempDir(), "workspace.json")
	proofPath = filepath.Join(t.TempDir(), "proof.json")
	return root, ciPath, workspacePath, proofPath, watch, digest
}

func baseCI() CIObservation {
	t0 := providerTime()
	return CIObservation{
		Version: 1, Repo: "checkout", FailureRef: "ci-run7-job3-a2",
		FailureRevision: "failure-rev", RunID: "ci-run-7", JobID: "integration-test",
		JobAttempt: "2", Operation: "charge", Test: "lock",
		ErrorCode: "flaky_db_lock", StackTag: "retry_transaction", DBEngine: "postgres",
		Sequence: 5, ObservedAt: t0, ExpiresAt: t0.Add(time.Hour),
	}
}

func baseWorkspace() WorkspaceObservation {
	t0 := providerTime()
	return WorkspaceObservation{
		Version: 1, Repo: "checkout", Operation: "charge", Test: "lock",
		RuntimeDBEngine: "postgres", Path: "service/payment/charge.go", Stage: "fix_ci",
		Sequence: 6, ObservedAt: t0, ExpiresAt: t0.Add(time.Hour),
	}
}

func baseProof(digest string) ProofObservation {
	t0 := providerTime()
	return ProofObservation{
		Version: 1, Repo: "checkout", Operation: "charge", Test: "lock",
		RetrySafe: boolPointer(true), Digest: digest, Sequence: 7,
		ObservedAt: t0, ExpiresAt: t0.Add(time.Hour),
	}
}

func TestCollectorSeparatesHistoricalAndCurrentDB(t *testing.T) {
	ctx := context.Background()
	st, _ := newProviderStore(t)
	root, ciPath, workspacePath, proofPath, watch, digest := providerFixture(t)
	writeJSONFile(t, ciPath, baseCI())
	writeJSONFile(t, workspacePath, baseWorkspace())
	writeJSONFile(t, proofPath, baseProof(digest))
	collector := &Collector{
		Store: st, CI: &CIProvider{File: ciPath}, Workspace: &WorkspaceProvider{File: workspacePath},
		Proof: &ProofProvider{Root: root, File: proofPath, WatchPaths: watch},
	}
	collection, err := collector.Collect(ctx, "run-1", providerScope())
	if err != nil {
		t.Fatal(err)
	}
	if collection.Scope.FailureRevision != "failure-rev" || collection.Scope.RunID != "ci-run-7" ||
		collection.Scope.JobID != "integration-test" || collection.Scope.JobAttempt != "2" {
		t.Fatalf("resolved scope = %+v", collection.Scope)
	}
	if mustFact(t, collection.Facts, "db.engine").Value != "postgres" ||
		mustFact(t, collection.Facts, "runtime.db_engine").Value != "postgres" ||
		mustFact(t, collection.Facts, "retry_safe").Value != "true" ||
		mustFact(t, collection.Facts, "retry_safe").DependencyDigest != digest ||
		mustFact(t, collection.Facts, "path").Value != "service/payment/charge.go" ||
		mustFact(t, collection.Facts, "stage").Value != "fix_ci" {
		t.Fatalf("initial facts = %+v", collection.Facts)
	}
	if fact := mustFact(t, collection.Facts, "db.engine"); fact.Class != domain.Failure || fact.Scope != collection.Scope {
		t.Fatalf("historical fact scope/class = %+v", fact)
	}

	workspace := baseWorkspace()
	workspace.RuntimeDBEngine = "mysql"
	workspace.Sequence = 8
	writeJSONFile(t, workspacePath, workspace)
	collection, err = collector.Collect(ctx, "run-1", providerScope())
	if err != nil {
		t.Fatal(err)
	}
	if mustFact(t, collection.Facts, "db.engine").Value != "postgres" ||
		mustFact(t, collection.Facts, "runtime.db_engine").Value != "mysql" ||
		mustFact(t, collection.Facts, "retry_safe").Value != "true" {
		t.Fatalf("after current DB switch = %+v", collection.Facts)
	}

	// A lower sequence arriving later cannot restore the old runtime value.
	workspace.RuntimeDBEngine = "postgres"
	workspace.Sequence = 6
	writeJSONFile(t, workspacePath, workspace)
	collection, err = collector.Collect(ctx, "run-1", providerScope())
	if err != nil {
		t.Fatal(err)
	}
	if mustFact(t, collection.Facts, "runtime.db_engine").Value != "mysql" {
		t.Fatalf("stale runtime value resurrected: %+v", collection.Facts)
	}
}

func TestCollectorMissingFieldsAndWithdrawal(t *testing.T) {
	ctx := context.Background()
	st, _ := newProviderStore(t)
	root, ciPath, workspacePath, proofPath, watch, digest := providerFixture(t)
	ci := baseCI()
	ci.DBEngine = ""
	ci.StackTag = ""
	ci.Sequence = 1
	workspace := baseWorkspace()
	workspace.RuntimeDBEngine = ""
	workspace.Path = ""
	workspace.Sequence = 2
	writeJSONFile(t, ciPath, ci)
	writeJSONFile(t, workspacePath, workspace)
	writeJSONFile(t, proofPath, baseProof(digest))
	collector := &Collector{
		Store: st, CI: &CIProvider{File: ciPath}, Workspace: &WorkspaceProvider{File: workspacePath},
		Proof: &ProofProvider{Root: root, File: proofPath, WatchPaths: watch},
	}
	collection, err := collector.Collect(ctx, "run-missing", providerScope())
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"db.engine", "stack_tag", "runtime.db_engine", "path"} {
		if findFact(collection.Facts, field) != nil {
			t.Fatalf("missing field %q was fabricated: %+v", field, collection.Facts)
		}
	}
	if mustFact(t, collection.Facts, "ci.job").Value != "integration-test" ||
		mustFact(t, collection.Facts, "error.code").Value != "flaky_db_lock" ||
		mustFact(t, collection.Facts, "stage").Value != "fix_ci" {
		t.Fatalf("present fields were lost: %+v", collection.Facts)
	}

	ci.Withdrawn = true
	ci.Sequence = 3
	workspace.Withdrawn = true
	workspace.Sequence = 4
	writeJSONFile(t, ciPath, ci)
	writeJSONFile(t, workspacePath, workspace)
	collection, err = collector.Collect(ctx, "run-missing", providerScope())
	if err != nil {
		t.Fatal(err)
	}
	if fact := mustFact(t, collection.Facts, "db.engine"); !fact.Withdrawn {
		t.Fatalf("withdrawn CI fact = %+v", fact)
	}
	if fact := mustFact(t, collection.Facts, "runtime.db_engine"); !fact.Withdrawn {
		t.Fatalf("withdrawn workspace fact = %+v", fact)
	}
}

func TestCollectorConflictAndExpiry(t *testing.T) {
	ctx := context.Background()
	st, _ := newProviderStore(t)
	workspacePath := filepath.Join(t.TempDir(), "workspace.json")
	workspace := baseWorkspace()
	workspace.Sequence = 10
	writeJSONFile(t, workspacePath, workspace)
	collector := &Collector{Store: st, Workspace: &WorkspaceProvider{File: workspacePath}}
	collection, err := collector.Collect(ctx, "run-conflict", providerScope())
	if err != nil {
		t.Fatal(err)
	}
	if mustFact(t, collection.Facts, "runtime.db_engine").Value != "postgres" {
		t.Fatal("initial workspace value missing")
	}

	workspace.RuntimeDBEngine = "mysql"
	writeJSONFile(t, workspacePath, workspace)
	collection, err = collector.Collect(ctx, "run-conflict", providerScope())
	if err != nil {
		t.Fatal(err)
	}
	if fact := mustFact(t, collection.Facts, "runtime.db_engine"); fact.Value != "" {
		t.Fatalf("conflict fact was exposed as a value: %+v", fact)
	}
	head, err := st.GetFactHead(ctx, "run-conflict", "runtime.db_engine", "runtime")
	if err != nil || !head.Conflict {
		t.Fatalf("stored conflict head = %+v err=%v", head, err)
	}

	workspace.RuntimeDBEngine = "sqlite"
	workspace.Sequence = 11
	workspace.ExpiresAt = providerTime().Add(2 * time.Hour)
	writeJSONFile(t, workspacePath, workspace)
	collection, err = collector.Collect(ctx, "run-conflict", providerScope())
	if err != nil {
		t.Fatal(err)
	}
	fact := mustFact(t, collection.Facts, "runtime.db_engine")
	if fact.Value != "sqlite" || !fact.ExpiresAt.Equal(workspace.ExpiresAt) {
		t.Fatalf("newer fact after conflict = %+v", fact)
	}
	head, err = st.GetFactHead(ctx, "run-conflict", "runtime.db_engine", "runtime")
	if err != nil || head.Conflict {
		t.Fatalf("conflict not cleared by newer sequence: %+v err=%v", head, err)
	}
}

func TestProofBindsDigestAndIncompleteDependency(t *testing.T) {
	root := t.TempDir()
	writeTextFile(t, filepath.Join(root, "service", "payment", "charge.go"), "package payment\n")
	writeTextFile(t, filepath.Join(root, "go.mod"), "module checkout\n")
	watch := []string{"service/payment/charge.go", "go.mod"}
	first, err := DependencyDigest(root, "charge", "lock", watch)
	if err != nil {
		t.Fatal(err)
	}
	otherOperation, err := DependencyDigest(root, "refund", "lock", watch)
	if err != nil || otherOperation == first {
		t.Fatalf("operation not bound: %v %q", err, otherOperation)
	}
	otherTest, err := DependencyDigest(root, "charge", "other", watch)
	if err != nil || otherTest == first {
		t.Fatalf("test not bound: %v %q", err, otherTest)
	}
	writeTextFile(t, filepath.Join(root, "service", "payment", "charge.go"), "package payment\n// changed\n")
	changed, err := DependencyDigest(root, "charge", "lock", watch)
	if err != nil || changed == first {
		t.Fatalf("file bytes not bound: %v %q", err, changed)
	}
	if err := os.Remove(filepath.Join(root, "go.mod")); err != nil {
		t.Fatal(err)
	}
	if _, err := DependencyDigest(root, "charge", "lock", watch); err == nil {
		t.Fatal("incomplete dependency set produced a digest")
	}

	ctx := context.Background()
	st, _ := newProviderStore(t)
	root2 := t.TempDir()
	writeTextFile(t, filepath.Join(root2, "service", "payment", "charge.go"), "package payment\n")
	writeTextFile(t, filepath.Join(root2, "go.mod"), "module checkout\n")
	digest, err := DependencyDigest(root2, "charge", "lock", watch)
	if err != nil {
		t.Fatal(err)
	}
	proofPath := filepath.Join(t.TempDir(), "proof.json")
	writeJSONFile(t, proofPath, baseProof(digest))
	collector := &Collector{Store: st, Proof: &ProofProvider{Root: root2, File: proofPath, WatchPaths: watch}}
	collection, err := collector.Collect(ctx, "run-proof", providerScope())
	if err != nil {
		t.Fatal(err)
	}
	if fact := mustFact(t, collection.Facts, "retry_safe"); fact.Value != "true" || fact.DependencyDigest != digest {
		t.Fatalf("bound proof = %+v", fact)
	}

	// Changing implementation bytes invalidates the old proof.
	writeTextFile(t, filepath.Join(root2, "service", "payment", "charge.go"), "package payment\n// modified\n")
	collection, err = collector.Collect(ctx, "run-proof", providerScope())
	if err != nil {
		t.Fatal(err)
	}
	if fact := mustFact(t, collection.Facts, "retry_safe"); fact.Value == "true" {
		t.Fatalf("stale proof still verified: %+v", fact)
	}
	// Removing a watched file is an incomplete dependency set, also invalidating it.
	if err := os.Remove(filepath.Join(root2, "go.mod")); err != nil {
		t.Fatal(err)
	}
	collection, err = collector.Collect(ctx, "run-proof", providerScope())
	if err != nil {
		t.Fatal(err)
	}
	if fact := mustFact(t, collection.Facts, "retry_safe"); fact.Value == "true" {
		t.Fatalf("incomplete dependency proof still verified: %+v", fact)
	}
}

func TestCollectorJobRerunKeepsAttemptsSeparate(t *testing.T) {
	ctx := context.Background()
	st, _ := newProviderStore(t)
	ciPath := filepath.Join(t.TempDir(), "ci.json")
	ci := baseCI()
	ci.JobAttempt = "2"
	ci.Sequence = 5
	writeJSONFile(t, ciPath, ci)
	collector := &Collector{Store: st, CI: &CIProvider{File: ciPath}}
	second, err := collector.Collect(ctx, "run-attempt-2", providerScope())
	if err != nil {
		t.Fatal(err)
	}
	if second.Scope.JobAttempt != "2" {
		t.Fatalf("attempt 2 scope = %+v", second.Scope)
	}
	ci.JobAttempt = "3"
	ci.Sequence = 6
	writeJSONFile(t, ciPath, ci)
	third, err := collector.Collect(ctx, "run-attempt-3", providerScope())
	if err != nil {
		t.Fatal(err)
	}
	if third.Scope.JobAttempt != "3" || mustFact(t, third.Facts, "db.engine").Scope.JobAttempt != "3" {
		t.Fatalf("attempt 3 scope = %+v", third.Scope)
	}
	oldRun, err := st.GetRun(ctx, "run-attempt-2")
	if err != nil || oldRun.Scope.JobAttempt != "2" {
		t.Fatalf("old attempt run was overwritten: %+v err=%v", oldRun, err)
	}
	oldHeads, err := st.ListFactHeads(ctx, "run-attempt-2")
	if err != nil || len(oldHeads) == 0 || oldHeads[0].Fact.Scope.JobAttempt != "2" {
		t.Fatalf("old attempt facts lost: %+v err=%v", oldHeads, err)
	}
}

func TestGitProviderEmitsProjectForTrustedCommit(t *testing.T) {
	ctx := context.Background()
	repoDir := filepath.Join(t.TempDir(), "checkout")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) string {
		cmd := exec.Command("git", append([]string{"-C", repoDir}, args...)...)
		output, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, output)
		}
		return strings.TrimSpace(string(output))
	}
	git("init", "-b", "main")
	git("config", "user.name", "DevContext Test")
	git("config", "user.email", "devcontext@example.invalid")
	git("config", "commit.gpgsign", "false")
	writeTextFile(t, filepath.Join(repoDir, "README.md"), "provider fixture\n")
	git("add", "-A")
	git("commit", "--quiet", "-m", "initial")
	commit := git("rev-parse", "HEAD")

	trustPath := filepath.Join(t.TempDir(), "trust.json")
	policyJSON := store.TrustPolicy{
		Version: store.TrustConfigVersion,
		Repositories: []store.TrustedRepository{{
			RepoID: "checkout", Root: repoDir, Branch: "main", Commit: commit,
			SyncedAt: providerTime(),
		}},
	}
	writeJSONFile(t, trustPath, policyJSON)
	policy, err := store.LoadTrustPolicy(trustPath)
	if err != nil {
		t.Fatal(err)
	}
	st, _ := newProviderStore(t)
	provider := &GitProvider{Policy: policy, Rules: store.NewGitRuleStore(policy)}
	collector := &Collector{Store: st, Git: provider}
	scope := providerScope()
	scope.BaseRevision = commit
	collection, err := collector.Collect(ctx, "run-git", scope)
	if err != nil {
		t.Fatal(err)
	}
	project := mustFact(t, collection.Facts, "project")
	if project.Value != "checkout" || project.Stream != "git" || project.Class != domain.Project ||
		project.EvidenceRef != commit || project.Scope.BaseRevision != commit {
		t.Fatalf("project fact = %+v", project)
	}
	untrustedScope := scope
	untrustedScope.BaseRevision = strings.Repeat("b", 40)
	facts, err := provider.Collect(ctx, untrustedScope)
	if err != nil || len(facts) != 0 {
		t.Fatalf("untrusted base revision facts=%+v err=%v", facts, err)
	}
	if _, ok := policy.Ref("checkout"); !ok {
		t.Fatal("trusted ref disappeared")
	}
}
