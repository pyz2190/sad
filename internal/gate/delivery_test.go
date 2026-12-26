package gate

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pyz2190/sad/internal/domain"
	"github.com/pyz2190/sad/internal/store"
)

type mutableClock struct{ now time.Time }

func (c *mutableClock) Now() time.Time { return c.now }

type deliveryFixture struct {
	t         *testing.T
	ctx       context.Context
	repoDir   string
	trustPath string
	policy    *store.TrustPolicy
	dbPath    string
	db        *store.Store
	rules     *store.GitRuleStore
	gate      *DeliveryGate
	clock     *mutableClock
	syncedAt  time.Time
	commitA   string
}

func deliverySpec(id string, revision uint64, hint string) store.RuleSpec {
	return store.RuleSpec{
		ID: id, Owner: "payments", Project: "checkout", Kind: "correction", Risk: "medium",
		Revision: revision,
		IncludeAll: []store.ConditionSpec{
			{Field: "stage", Op: "eq", Values: []string{"fix_ci"}},
		},
		NoExclusionsConfirmed: true,
		Suite:                 "payment_valid",
		Hint:                  hint,
	}
}

func writeRulesManifest(t *testing.T, repoDir string, specs ...store.RuleSpec) {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"v": 1, "rules": specs})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(repoDir, filepath.FromSlash(store.RulesManifestPath))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

func deliveryGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, output)
	}
	return strings.TrimSpace(string(output))
}

func writeDeliveryPolicy(t *testing.T, path, repoDir, commit string, syncedAt time.Time) *store.TrustPolicy {
	t.Helper()
	policy := store.TrustPolicy{
		Version: store.TrustConfigVersion,
		Repositories: []store.TrustedRepository{{
			RepoID: "checkout", Root: repoDir, Branch: "main", Commit: commit, SyncedAt: syncedAt,
		}},
	}
	raw, err := json.MarshalIndent(policy, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.LoadTrustPolicy(path)
	if err != nil {
		t.Fatal(err)
	}
	return loaded
}

func newDeliveryFixture(t *testing.T) *deliveryFixture {
	t.Helper()
	ctx := context.Background()
	repoDir := filepath.Join(t.TempDir(), "checkout")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	deliveryGit(t, repoDir, "init", "-b", "main")
	deliveryGit(t, repoDir, "config", "user.name", "DevContext Test")
	deliveryGit(t, repoDir, "config", "user.email", "devcontext@example.invalid")
	deliveryGit(t, repoDir, "config", "commit.gpgsign", "false")
	deliveryGit(t, repoDir, "config", "core.autocrlf", "false")
	writeRulesManifest(t, repoDir,
		deliverySpec("payment.retry", 3, "old revision"),
		deliverySpec("cache.warm", 1, "cache hint"),
	)
	deliveryGit(t, repoDir, "add", "-A")
	deliveryGit(t, repoDir, "commit", "--quiet", "-m", "trusted rules A")
	commitA := deliveryGit(t, repoDir, "rev-parse", "HEAD")

	syncedAt := time.Date(2026, 12, 20, 3, 0, 0, 0, time.UTC)
	trustPath := filepath.Join(t.TempDir(), "trust.json")
	policy := writeDeliveryPolicy(t, trustPath, repoDir, commitA, syncedAt)
	dbPath := filepath.Join(t.TempDir(), "state.db")
	db, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	clock := &mutableClock{now: syncedAt}
	rules := store.NewGitRuleStore(policy, store.WithRuleCache(db))
	return &deliveryFixture{
		t: t, ctx: ctx, repoDir: repoDir, trustPath: trustPath, policy: policy, dbPath: dbPath,
		db: db, rules: rules, gate: NewDeliveryGate(policy, rules, db, clock),
		clock: clock, syncedAt: syncedAt, commitA: commitA,
	}
}

func (f *deliveryFixture) rawExec(query string, args ...any) error {
	db, err := sql.Open(store.SQLiteDriver, f.dbPath)
	if err != nil {
		return err
	}
	defer db.Close()
	_, err = db.ExecContext(f.ctx, query, args...)
	return err
}

func deliveryRule(t *testing.T, set domain.RuleSet, id string) domain.Rule {
	t.Helper()
	for _, rule := range set.Rules {
		if rule.ID == id {
			return rule
		}
	}
	t.Fatalf("rule %q not found", id)
	return domain.Rule{}
}

func TestDeliveryGateFreshnessAndPause(t *testing.T) {
	f := newDeliveryFixture(t)
	ref, ok := f.policy.Ref("checkout")
	if !ok {
		t.Fatal("missing trusted ref")
	}
	set, err := f.rules.Load(f.ctx, ref)
	if err != nil {
		t.Fatal(err)
	}
	rule := deliveryRule(t, set, "payment.retry")

	before, err := f.gate.Check(f.ctx, ref, set, rule)
	if err != nil || before.Status != DeliveryBlocked || before.Reason != DeliveryReasonNotSynced {
		t.Fatalf("before sync decision=%+v err=%v", before, err)
	}
	result, err := f.gate.Sync(f.ctx, "checkout")
	if err != nil {
		t.Fatal(err)
	}
	if result.Active != 2 || result.Revoked != 0 || result.RulesetDigest != set.Digest {
		t.Fatalf("sync result = %+v", result)
	}
	allowed, err := f.gate.Check(f.ctx, ref, set, rule)
	if err != nil || allowed.Status != DeliveryAllowed || !allowed.AllowText || !allowed.AllowPreview {
		t.Fatalf("fresh decision=%+v err=%v", allowed, err)
	}

	// A private worktree edit cannot change the pinned-commit activation.
	writeRulesManifest(t, f.repoDir, deliverySpec("cache.warm", 1, "cache hint"))
	if _, err := f.gate.Sync(f.ctx, "checkout"); err != nil {
		t.Fatalf("sync with edited worktree: %v", err)
	}
	still, err := f.gate.Check(f.ctx, ref, set, rule)
	if err != nil || still.Status != DeliveryAllowed {
		t.Fatalf("worktree edit changed delivery: %+v err=%v", still, err)
	}

	if err := f.db.SetPaused(f.ctx, "checkout", true); err != nil {
		t.Fatal(err)
	}
	paused, err := f.gate.Check(f.ctx, ref, set, rule)
	if err != nil || paused.Status != DeliveryBlocked || paused.Reason != DeliveryReasonPaused ||
		paused.AllowText || paused.AllowPreview {
		t.Fatalf("paused decision=%+v err=%v", paused, err)
	}
	if err := f.db.SetPaused(f.ctx, "checkout", false); err != nil {
		t.Fatal(err)
	}

	f.clock.now = f.syncedAt.Add(FreshnessWindow)
	exact, err := f.gate.Check(f.ctx, ref, set, rule)
	if err != nil || exact.Status != DeliveryAllowed || !exact.AllowText {
		t.Fatalf("exact 24h decision=%+v err=%v", exact, err)
	}
	f.clock.now = f.syncedAt.Add(FreshnessWindow + time.Nanosecond)
	stale, err := f.gate.Check(f.ctx, ref, set, rule)
	if err != nil || stale.Status != DeliveryPreviewOnly || stale.AllowText || !stale.AllowPreview ||
		stale.Reason != DeliveryReasonStaleSync {
		t.Fatalf("over 24h decision=%+v err=%v", stale, err)
	}
}

func TestDeliveryGateRevokesAndIgnoresOldCache(t *testing.T) {
	f := newDeliveryFixture(t)
	refA, _ := f.policy.Ref("checkout")
	setA, err := f.rules.Load(f.ctx, refA)
	if err != nil {
		t.Fatal(err)
	}
	ruleA := deliveryRule(t, setA, "payment.retry")
	if _, err := f.gate.Sync(f.ctx, "checkout"); err != nil {
		t.Fatal(err)
	}
	oldIndex, ok, err := f.db.GetRuleIndex(f.ctx, "checkout", f.commitA, store.RuleParserVersion)
	if err != nil || !ok || oldIndex.RulesetDigest != setA.Digest {
		t.Fatalf("old index missing: ok=%v err=%v", ok, err)
	}

	// Next trusted revision removes payment.retry.
	writeRulesManifest(t, f.repoDir, deliverySpec("cache.warm", 1, "cache hint"))
	deliveryGit(t, f.repoDir, "add", "-A")
	deliveryGit(t, f.repoDir, "commit", "--quiet", "-m", "revoke payment.retry")
	commitB := deliveryGit(t, f.repoDir, "rev-parse", "HEAD")
	syncedB := f.syncedAt.Add(2 * time.Hour)
	policyB := writeDeliveryPolicy(t, f.trustPath, f.repoDir, commitB, syncedB)
	rulesB := store.NewGitRuleStore(policyB, store.WithRuleCache(f.db))
	f.clock.now = syncedB.Add(time.Hour)
	gateB := NewDeliveryGate(policyB, rulesB, f.db, f.clock)
	refB, _ := policyB.Ref("checkout")
	setB, err := rulesB.Load(f.ctx, refB)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rulesB.Load(f.ctx, refA); !errors.Is(err, store.ErrUntrusted) {
		t.Fatalf("old ref under new policy err=%v, want ErrUntrusted", err)
	}
	notCurrent, err := gateB.Check(f.ctx, refA, setA, ruleA)
	if err != nil || notCurrent.Status != DeliveryBlocked || notCurrent.Reason != DeliveryReasonNotCurrent {
		t.Fatalf("old ref before activation decision=%+v err=%v", notCurrent, err)
	}

	result, err := gateB.Sync(f.ctx, "checkout")
	if err != nil {
		t.Fatal(err)
	}
	if result.Active != 1 || result.Revoked != 1 || result.RulesetDigest != setB.Digest {
		t.Fatalf("revocation sync result=%+v", result)
	}
	revoked, err := gateB.Check(f.ctx, refB, setB, ruleA)
	if err != nil || revoked.Status != DeliveryBlocked || revoked.Reason != DeliveryReasonRevoked {
		t.Fatalf("revoked rule decision=%+v err=%v", revoked, err)
	}
	alive, err := gateB.Check(f.ctx, refB, setB, deliveryRule(t, setB, "cache.warm"))
	if err != nil || alive.Status != DeliveryAllowed || !alive.AllowText {
		t.Fatalf("remaining rule decision=%+v err=%v", alive, err)
	}
	if _, err := f.db.ActivateRules(f.ctx, refA, setA, f.clock.now); !errors.Is(err, store.ErrRevokedRevision) {
		t.Fatalf("old cache activation err=%v, want ErrRevokedRevision", err)
	}

	// A corrupt index for the new revision rebuilds from the new trusted commit.
	if err := f.rawExec(`UPDATE rule_index SET rule_json = '{' WHERE commit_sha = ? AND rule_id = 'cache.warm'`, commitB); err != nil {
		t.Fatal(err)
	}
	if _, err := gateB.Sync(f.ctx, "checkout"); err != nil {
		t.Fatalf("sync after index corruption: %v", err)
	}
	afterRebuild, err := gateB.Check(f.ctx, refB, setB, deliveryRule(t, setB, "cache.warm"))
	if err != nil || afterRebuild.Status != DeliveryAllowed {
		t.Fatalf("delivery after rebuild=%+v err=%v", afterRebuild, err)
	}
	stillRevoked, err := gateB.Check(f.ctx, refB, setB, ruleA)
	if err != nil || stillRevoked.Status != DeliveryBlocked || stillRevoked.Reason != DeliveryReasonRevoked {
		t.Fatalf("revocation was lost after rebuild: %+v err=%v", stillRevoked, err)
	}
}

func TestDeliveryGateFailedSyncLeavesPreviousState(t *testing.T) {
	f := newDeliveryFixture(t)
	if _, err := f.gate.Sync(f.ctx, "checkout"); err != nil {
		t.Fatal(err)
	}
	if err := f.rawExec(`
		CREATE TRIGGER fail_delivery_switch BEFORE INSERT ON rule_state
		WHEN NEW.rule_id = 'new.rule'
		BEGIN SELECT RAISE(ABORT, 'injected switch failure'); END`); err != nil {
		t.Fatal(err)
	}
	writeRulesManifest(t, f.repoDir,
		deliverySpec("payment.retry", 4, "new revision"),
		deliverySpec("cache.warm", 1, "cache hint"),
		deliverySpec("new.rule", 1, "new rule"),
	)
	deliveryGit(t, f.repoDir, "add", "-A")
	deliveryGit(t, f.repoDir, "commit", "--quiet", "-m", "switch with injected failure")
	commitB := deliveryGit(t, f.repoDir, "rev-parse", "HEAD")
	policyB := writeDeliveryPolicy(t, f.trustPath, f.repoDir, commitB, f.syncedAt.Add(time.Hour))
	rulesB := store.NewGitRuleStore(policyB, store.WithRuleCache(f.db))
	gateB := NewDeliveryGate(policyB, rulesB, f.db, f.clock)
	if _, err := gateB.Sync(f.ctx, "checkout"); err == nil {
		t.Fatal("Sync succeeded despite injected trigger failure")
	}
	state, err := f.db.GetRepoState(f.ctx, "checkout")
	if err != nil || state.ActiveCommit != f.commitA {
		t.Fatalf("state after failed sync=%+v err=%v", state, err)
	}
	active, err := f.db.GetActiveRule(f.ctx, "checkout", "payment.retry")
	if err != nil || active.Revision != 3 {
		t.Fatalf("old active rule after failed sync=%+v err=%v", active, err)
	}
	if _, err := f.db.GetActiveRule(f.ctx, "checkout", "new.rule"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("half-activated new rule err=%v, want ErrNotFound", err)
	}
}

func TestClockFromEnvAndTrustUnaffected(t *testing.T) {
	f := newDeliveryFixture(t)
	ref, _ := f.policy.Ref("checkout")
	if _, err := f.gate.Sync(f.ctx, "checkout"); err != nil {
		t.Fatal(err)
	}

	t.Setenv(DemoModeEnv, "1")
	t.Setenv(DemoNowEnv, "2030-01-01T00:00:00Z")
	clock, err := ClockFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	want := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	if !clock.Now().Equal(want) {
		t.Fatalf("demo clock = %v, want %v", clock.Now(), want)
	}
	forged := ref
	forged.Commit = strings.Repeat("f", 40)
	if _, err := f.rules.Load(f.ctx, forged); !errors.Is(err, store.ErrUntrusted) {
		t.Fatalf("demo clock changed trust check: err=%v", err)
	}
	t.Setenv(DemoModeEnv, "0")
	if _, err := ClockFromEnv(); err == nil {
		t.Fatal("demo clock accepted without explicit opt-in")
	}
}
