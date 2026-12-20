package store

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type testGitRepo struct {
	t   *testing.T
	dir string
}

func newTestGitRepo(t *testing.T, name string) *testGitRepo {
	t.Helper()
	dir := filepath.Join(t.TempDir(), name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	repo := &testGitRepo{t: t, dir: dir}
	repo.git("init", "-b", "main")
	repo.git("config", "user.name", "DevContext Test")
	repo.git("config", "user.email", "devcontext@example.invalid")
	repo.git("config", "commit.gpgsign", "false")
	repo.git("config", "core.autocrlf", "false")
	return repo
}

func (r *testGitRepo) git(args ...string) string {
	r.t.Helper()
	return r.gitInput(nil, args...)
}

func (r *testGitRepo) gitInput(stdin io.Reader, args ...string) string {
	r.t.Helper()
	cmd := exec.Command("git", append([]string{"-C", r.dir}, args...)...)
	cmd.Stdin = stdin
	output, err := cmd.CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %v: %v\n%s", args, err, output)
	}
	return strings.TrimSpace(string(output))
}

func (r *testGitRepo) write(rel, content string) {
	r.t.Helper()
	path := filepath.Join(r.dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		r.t.Fatal(err)
	}
}

func (r *testGitRepo) commit(message string) string {
	r.t.Helper()
	r.git("add", "-A")
	r.git("commit", "--quiet", "-m", message)
	return r.git("rev-parse", "HEAD")
}

func (r *testGitRepo) head() string {
	r.t.Helper()
	return r.git("rev-parse", "HEAD")
}

// symlinkCommit creates a mode-120000 entry through the index so the test
// does not depend on the host's symlink privilege (important on Windows).
func (r *testGitRepo) symlinkCommit(rel, target, message string) string {
	r.t.Helper()
	object := r.gitInput(strings.NewReader(target), "hash-object", "-w", "--stdin")
	r.git("update-index", "--add", "--cacheinfo", "120000,"+object+","+rel)
	tree := r.git("write-tree")
	parent := r.git("rev-parse", "HEAD")
	commit := r.git("commit-tree", tree, "-p", parent, "-m", message)
	r.git("update-ref", "HEAD", commit)
	return commit
}

func trustedRepo(repoID string, repo *testGitRepo, commit string) TrustedRepository {
	return TrustedRepository{
		RepoID:   repoID,
		Root:     repo.dir,
		Branch:   "main",
		Commit:   commit,
		SyncedAt: time.Date(2026, 12, 20, 3, 0, 0, 0, time.UTC),
	}
}

func writeTrustPolicy(t *testing.T, path string, repos ...TrustedRepository) *TrustPolicy {
	t.Helper()
	writePolicyJSON(t, path, TrustPolicy{Version: TrustConfigVersion, Repositories: repos})
	loaded, err := LoadTrustPolicy(path)
	if err != nil {
		t.Fatalf("LoadTrustPolicy: %v", err)
	}
	return loaded
}

func writePolicyJSON(t *testing.T, path string, policy TrustPolicy) {
	t.Helper()
	raw, err := json.MarshalIndent(policy, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func validRulesManifest(hint string) string {
	return fmt.Sprintf(`{
  "v": 1,
  "rules": [
    {
      "id": "payment.retry",
      "owner": "payments",
      "project": "checkout",
      "kind": "correction",
      "risk": "medium",
      "revision": 3,
      "expires_at": "2030-01-01T00:00:00Z",
      "include_all": [
        {"field": "path", "op": "prefix", "values": ["service/payment/"]},
        {"field": "stage", "op": "in", "values": ["fix_ci", "debug"]},
        {"field": "retry_safe", "op": "eq", "values": ["true"]}
      ],
      "include_any": [
        {"field": "stack_tag", "op": "eq", "values": ["retry_transaction"]}
      ],
      "exclude_any": [
        {"field": "runtime.db_engine", "op": "neq", "values": ["postgres"]}
      ],
      "no_exclusions_confirmed": false,
      "evidence": ["review-41"],
      "watch_paths": ["service/payment/charge.go"],
      "suite": "payment_valid",
      "hint": %q
    },
    {
      "id": "cache.warm",
      "owner": "platform",
      "project": "checkout",
      "kind": "correction",
      "risk": "low",
      "revision": 1,
      "expires_at": "2030-01-01T00:00:00Z",
      "include_all": [
        {"field": "stage", "op": "eq", "values": ["fix_ci"]}
      ],
      "include_any": [],
      "exclude_any": [],
      "no_exclusions_confirmed": true,
      "evidence": [],
      "watch_paths": [],
      "suite": "payment_valid",
      "hint": "CACHE-HINT"
    }
  ]
}`, hint)
}

func newRulesRepo(t *testing.T, hint string) (*testGitRepo, string) {
	t.Helper()
	repo := newTestGitRepo(t, "checkout")
	repo.write(RulesManifestPath, validRulesManifest(hint))
	repo.write("service/payment/charge.go", "package payment\n")
	commit := repo.commit("add trusted rules")
	return repo, commit
}
