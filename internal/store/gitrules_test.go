package store

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/pyz2190/sad/internal/domain"
)

func findRule(t *testing.T, set domain.RuleSet, id string) domain.Rule {
	t.Helper()
	for _, rule := range set.Rules {
		if rule.ID == id {
			return rule
		}
	}
	t.Fatalf("rule %q not found in %+v", id, set.Rules)
	return domain.Rule{}
}

func TestVerifyAnchorTipAndAncestry(t *testing.T) {
	ctx := context.Background()
	repo, pin := newRulesRepo(t, "TRUSTED")
	trusted := trustedRepo("checkout", repo, pin)
	s := NewGitRuleStore(nil)
	check := func(r TrustedRepository, valid bool) {
		t.Helper()
		err := s.verifyAnchor(ctx, r)
		if (valid && err != nil) || (!valid && !errors.Is(err, ErrUntrusted)) {
			t.Fatalf("want trusted=%t: %v", valid, err)
		}
	}
	check(trusted, true)
	other := trusted
	other.Branch = "missing"
	check(other, false)
	other = trusted
	other.Root = filepath.Join(repo.dir, "service")
	check(other, false)
	other = trusted
	other.Commit = strings.Repeat("0", 40)
	check(other, false)
	other.Commit = repo.git("rev-parse", "HEAD^{tree}")
	check(other, false)
	repo.write("docs/notes", "advance main")
	repo.commit("advance main")
	check(trusted, true)
	repo.git("switch", "-c", "unmerged")
	repo.write("docs/notes", "private change")
	other.Commit = repo.commit("only on another branch")
	check(other, false)
}

func TestPinnedRuleReadsIgnoreReplacementRefsAndGitEnvironment(t *testing.T) {
	repo, pin := newRulesRepo(t, "PINNED")
	repo.write(RulesManifestPath, validRulesManifest("REPLACEMENT"))
	replacement := repo.commit("replacement")
	repo.git("replace", pin, replacement)
	policy := writeTrustPolicy(t, filepath.Join(t.TempDir(), "trust.json"), trustedRepo("checkout", repo, pin))
	ref, _ := policy.Ref("checkout")
	t.Setenv("GIT_DIR", t.TempDir())
	set, err := NewGitRuleStore(policy).Load(context.Background(), ref)
	if err != nil {
		t.Fatal(err)
	}
	if hint := findRule(t, set, "payment.retry").Hint; hint != "PINNED" {
		t.Fatalf("hint=%s", hint)
	}
}

func TestGitRuleStoreLoadsPinnedCommitNotBranchOrWorktree(t *testing.T) {
	ctx := context.Background()
	repo, trusted := newRulesRepo(t, "TRUSTED-HINT")

	repo.git("switch", "-c", "unmerged")
	repo.write(RulesManifestPath, validRulesManifest("UNMERGED-HINT"))
	unmerged := repo.commit("unmerged rules")
	if unmerged == trusted {
		t.Fatal("unmerged commit unexpectedly equals trusted commit")
	}
	repo.git("switch", "main")

	trustPath := filepath.Join(t.TempDir(), "trust.json")
	policy := writeTrustPolicy(t, trustPath, trustedRepo("checkout", repo, trusted))
	ref, ok := policy.Ref("checkout")
	if !ok {
		t.Fatal("policy.Ref did not return the trusted repository")
	}
	store := NewGitRuleStore(policy)

	set, err := store.Load(ctx, ref)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(set.Rules) != 2 || set.Rules[0].ID != "cache.warm" || set.Rules[1].ID != "payment.retry" {
		t.Fatalf("rules = %+v, want two rules sorted by id", set.Rules)
	}
	payment := findRule(t, set, "payment.retry")
	if payment.Hint != "TRUSTED-HINT" || payment.Revision != 3 {
		t.Fatalf("payment rule = %+v, want trusted commit content", payment)
	}
	if !strings.HasPrefix(payment.Digest, "sha256:") || !strings.HasPrefix(set.Digest, "sha256:") {
		t.Fatalf("missing digests: rule=%q set=%q", payment.Digest, set.Digest)
	}
	if set.Digest != digestRuleSet(set.Rules) {
		t.Fatalf("ruleset digest %q does not cover the returned rules", set.Digest)
	}
	if set.Ref.RepoID != ref.RepoID || set.Ref.Root != ref.Root ||
		set.Ref.Commit != ref.Commit || !set.Ref.SyncedAt.Equal(ref.SyncedAt) {
		t.Fatalf("ruleset ref = %+v, want %+v", set.Ref, ref)
	}
	if len(payment.WatchPaths) != 1 || payment.WatchPaths[0] != "service/payment/charge.go" {
		t.Fatalf("watch paths = %v", payment.WatchPaths)
	}

	// Switching to the unmerged branch does not change the pinned commit.
	repo.git("switch", "unmerged")
	again, err := store.Load(ctx, ref)
	if err != nil {
		t.Fatalf("Load on unmerged branch: %v", err)
	}
	if again.Digest != set.Digest || findRule(t, again, "payment.retry").Hint != "TRUSTED-HINT" {
		t.Fatalf("branch switch changed trusted rules: digest=%q hint=%q",
			again.Digest, findRule(t, again, "payment.retry").Hint)
	}

	// A private working-tree edit is never used either.
	repo.git("switch", "main")
	repo.write(RulesManifestPath, validRulesManifest("WORKTREE-HINT"))
	afterEdit, err := store.Load(ctx, ref)
	if err != nil {
		t.Fatalf("Load after worktree edit: %v", err)
	}
	if afterEdit.Digest != set.Digest || findRule(t, afterEdit, "payment.retry").Hint != "TRUSTED-HINT" {
		t.Fatalf("worktree edit changed trusted rules: digest=%q hint=%q",
			afterEdit.Digest, findRule(t, afterEdit, "payment.retry").Hint)
	}

	// Passing the unmerged commit as a ref is rejected by the local policy.
	forged := ref
	forged.Commit = unmerged
	if _, err := store.Load(ctx, forged); !errors.Is(err, ErrUntrusted) {
		t.Fatalf("unmerged commit err = %v, want ErrUntrusted", err)
	}

	// Even if a local config pinned the unmerged commit, it is not reachable
	// from the authorized branch and must not load.
	badPolicy := writeTrustPolicy(t, filepath.Join(t.TempDir(), "bad-trust.json"),
		trustedRepo("checkout", repo, unmerged))
	badRef, ok := badPolicy.Ref("checkout")
	if !ok {
		t.Fatal("badPolicy.Ref did not return a ref")
	}
	if _, err := NewGitRuleStore(badPolicy).Load(ctx, badRef); !errors.Is(err, ErrUntrusted) {
		t.Fatalf("unmerged branch commit err = %v, want ErrUntrusted", err)
	}

	if _, err := store.Load(ctx, domain.TrustedRef{}); !errors.Is(err, ErrUntrusted) {
		t.Fatalf("missing trust err = %v, want ErrUntrusted", err)
	}
}

func TestGitRuleStoreIsolatesRepositories(t *testing.T) {
	ctx := context.Background()
	repoA, commitA := newRulesRepo(t, "A-HINT")
	repoB, commitB := newRulesRepo(t, "B-HINT")

	trustPath := filepath.Join(t.TempDir(), "trust.json")
	policy := writeTrustPolicy(t, trustPath,
		trustedRepo("checkout", repoA, commitA),
		trustedRepo("other", repoB, commitB),
	)
	store := NewGitRuleStore(policy)
	refA, _ := policy.Ref("checkout")
	refB, _ := policy.Ref("other")

	setA, err := store.Load(ctx, refA)
	if err != nil {
		t.Fatalf("Load repo A: %v", err)
	}
	if findRule(t, setA, "payment.retry").Hint != "A-HINT" {
		t.Fatalf("repo A returned %+v", setA.Rules)
	}
	setB, err := store.Load(ctx, refB)
	if err != nil {
		t.Fatalf("Load repo B: %v", err)
	}
	if findRule(t, setB, "payment.retry").Hint != "B-HINT" {
		t.Fatalf("repo B returned %+v", setB.Rules)
	}

	forgedRoot := refA
	forgedRoot.Root = repoB.dir
	forgedRoot.Commit = commitB
	if _, err := store.Load(ctx, forgedRoot); !errors.Is(err, ErrUntrusted) {
		t.Fatalf("cross-repo root err = %v, want ErrUntrusted", err)
	}
	forgedID := refB
	forgedID.Root = repoA.dir
	forgedID.Commit = commitA
	if _, err := store.Load(ctx, forgedID); !errors.Is(err, ErrUntrusted) {
		t.Fatalf("cross-repo id err = %v, want ErrUntrusted", err)
	}
}

func TestGitRuleStoreRejectsUnsafeWatchPaths(t *testing.T) {
	ctx := context.Background()
	for i, watchPath := range []string{
		"../other/secret.txt",
		"/etc/passwd",
		"C:/Windows/win.ini",
		`service\payment\charge.go`,
		"service/../charge.go",
		"./service/payment/charge.go",
	} {
		t.Run(fmt.Sprintf("case-%d", i), func(t *testing.T) {
			manifest := strings.Replace(
				validRulesManifest("TRUSTED-HINT"),
				`"watch_paths": ["service/payment/charge.go"]`,
				`"watch_paths": [`+strconv.Quote(watchPath)+`]`,
				1,
			)
			repo := newTestGitRepo(t, "checkout")
			repo.write(RulesManifestPath, manifest)
			repo.write("service/payment/charge.go", "package payment\n")
			commit := repo.commit("unsafe watch path")
			policy := writeTrustPolicy(t, filepath.Join(t.TempDir(), "trust.json"),
				trustedRepo("checkout", repo, commit))
			ref, _ := policy.Ref("checkout")
			_, err := NewGitRuleStore(policy).Load(ctx, ref)
			if !errors.Is(err, ErrUnsafePath) {
				t.Fatalf("watch path %q: err = %v, want ErrUnsafePath", watchPath, err)
			}
		})
	}
}

func TestGitRuleStoreRejectsSymlinkWatchPath(t *testing.T) {
	ctx := context.Background()
	repo, _ := newRulesRepo(t, "TRUSTED-HINT")
	commit := repo.symlinkCommit("service/payment/charge.go", "../../../outside.txt", "symlink watch path")
	policy := writeTrustPolicy(t, filepath.Join(t.TempDir(), "trust.json"),
		trustedRepo("checkout", repo, commit))
	ref, _ := policy.Ref("checkout")
	_, err := NewGitRuleStore(policy).Load(ctx, ref)
	if !errors.Is(err, ErrUnsafePath) {
		t.Fatalf("symlink watch path err = %v, want ErrUnsafePath", err)
	}
}

func TestGitRuleStoreRejectsSymlinkManifest(t *testing.T) {
	ctx := context.Background()
	repo := newTestGitRepo(t, "checkout")
	repo.write("README.md", "no manifest yet\n")
	repo.commit("initial")
	commit := repo.symlinkCommit(RulesManifestPath, "../outside.json", "symlink manifest")
	policy := writeTrustPolicy(t, filepath.Join(t.TempDir(), "trust.json"),
		trustedRepo("checkout", repo, commit))
	ref, _ := policy.Ref("checkout")
	_, err := NewGitRuleStore(policy).Load(ctx, ref)
	if !errors.Is(err, ErrUnsafePath) {
		t.Fatalf("symlink manifest err = %v, want ErrUnsafePath", err)
	}
}

func TestGitRuleStoreReportsMissingManifest(t *testing.T) {
	ctx := context.Background()
	repo := newTestGitRepo(t, "checkout")
	repo.write("README.md", "no rules here\n")
	commit := repo.commit("initial")
	policy := writeTrustPolicy(t, filepath.Join(t.TempDir(), "trust.json"),
		trustedRepo("checkout", repo, commit))
	ref, _ := policy.Ref("checkout")
	_, err := NewGitRuleStore(policy).Load(ctx, ref)
	if !errors.Is(err, ErrRulesMissing) {
		t.Fatalf("missing manifest err = %v, want ErrRulesMissing", err)
	}
}

func TestRuleIndexRebuildsFromTrustedCommit(t *testing.T) {
	ctx := context.Background()
	repo, trusted := newRulesRepo(t, "TRUSTED-HINT")
	policy := writeTrustPolicy(t, filepath.Join(t.TempDir(), "trust.json"),
		trustedRepo("checkout", repo, trusted))
	db, _ := newMigratedTest(t)
	store := NewGitRuleStore(policy, WithRuleCache(db))
	ref, _ := policy.Ref("checkout")

	first, err := store.Load(ctx, ref)
	if err != nil {
		t.Fatalf("first Load: %v", err)
	}
	index, ok, err := db.GetRuleIndex(ctx, "checkout", trusted, RuleParserVersion)
	if err != nil || !ok || len(index.Rules) != 2 || index.RulesetDigest != first.Digest {
		t.Fatalf("index after first Load: ok=%v err=%v %+v", ok, err, index)
	}

	if _, err := db.db.ExecContext(ctx,
		`UPDATE rule_index SET rule_json = '{' WHERE rule_id = 'payment.retry'`); err != nil {
		t.Fatal(err)
	}
	// A rebuild must use the pinned commit, not this edited working tree.
	repo.write(RulesManifestPath, validRulesManifest("WORKTREE-HINT"))
	rebuilt, err := store.Load(ctx, ref)
	if err != nil {
		t.Fatalf("Load after rule_json corruption: %v", err)
	}
	if rebuilt.Digest != first.Digest || findRule(t, rebuilt, "payment.retry").Hint != "TRUSTED-HINT" {
		t.Fatalf("rebuilt set = %+v", rebuilt.Rules)
	}
	index, ok, err = db.GetRuleIndex(ctx, "checkout", trusted, RuleParserVersion)
	if err != nil || !ok {
		t.Fatalf("index after first rebuild: ok=%v err=%v", ok, err)
	}
	rules, err := rulesFromIndex(index)
	if err != nil || findRule(t, domain.RuleSet{Rules: rules}, "payment.retry").Hint != "TRUSTED-HINT" {
		t.Fatalf("repaired index rules=%+v err=%v", rules, err)
	}

	if _, err := db.db.ExecContext(ctx,
		`UPDATE rule_index SET ruleset_digest = 'sha256:tampered' WHERE rule_id = 'cache.warm'`); err != nil {
		t.Fatal(err)
	}
	if _, _, err := db.GetRuleIndex(ctx, "checkout", trusted, RuleParserVersion); !errors.Is(err, ErrIndexCorrupt) {
		t.Fatalf("mixed digest err = %v, want ErrIndexCorrupt", err)
	}
	rebuilt, err = store.Load(ctx, ref)
	if err != nil {
		t.Fatalf("Load after digest corruption: %v", err)
	}
	if rebuilt.Digest != first.Digest || findRule(t, rebuilt, "payment.retry").Hint != "TRUSTED-HINT" {
		t.Fatalf("rebuilt set after digest corruption = %+v", rebuilt.Rules)
	}
	index, ok, err = db.GetRuleIndex(ctx, "checkout", trusted, RuleParserVersion)
	if err != nil || !ok || index.RulesetDigest != first.Digest {
		t.Fatalf("index after second rebuild: ok=%v err=%v digest=%q", ok, err, index.RulesetDigest)
	}
}

func TestRuleIndexCacheDoesNotRestoreRevokedRevision(t *testing.T) {
	ctx := context.Background()
	repo, commitA := newRulesRepo(t, "OLD-HINT")
	trustPath := filepath.Join(t.TempDir(), "trust.json")
	policyA := writeTrustPolicy(t, trustPath, trustedRepo("checkout", repo, commitA))
	db, _ := newMigratedTest(t)
	storeA := NewGitRuleStore(policyA, WithRuleCache(db))
	refA, _ := policyA.Ref("checkout")
	oldSet, err := storeA.Load(ctx, refA)
	if err != nil {
		t.Fatalf("Load old revision: %v", err)
	}
	if findRule(t, oldSet, "payment.retry").Hint != "OLD-HINT" {
		t.Fatalf("old revision hint = %q", findRule(t, oldSet, "payment.retry").Hint)
	}

	repo.write(RulesManifestPath, validRulesManifest("NEW-HINT"))
	commitB := repo.commit("revise trusted rules")
	policyB := writeTrustPolicy(t, trustPath, trustedRepo("checkout", repo, commitB))
	storeB := NewGitRuleStore(policyB, WithRuleCache(db))
	refB, _ := policyB.Ref("checkout")
	newSet, err := storeB.Load(ctx, refB)
	if err != nil {
		t.Fatalf("Load new revision: %v", err)
	}
	if findRule(t, newSet, "payment.retry").Hint != "NEW-HINT" || newSet.Digest == oldSet.Digest {
		t.Fatalf("new revision = %+v digest=%q", newSet.Rules, newSet.Digest)
	}
	if _, err := storeB.Load(ctx, refA); !errors.Is(err, ErrUntrusted) {
		t.Fatalf("old ref under new policy err = %v, want ErrUntrusted", err)
	}
	if index, ok, err := db.GetRuleIndex(ctx, "checkout", commitA, RuleParserVersion); err != nil ||
		!ok || index.RulesetDigest != oldSet.Digest {
		t.Fatalf("old cached index changed: ok=%v err=%v %+v", ok, err, index)
	}
	if index, ok, err := db.GetRuleIndex(ctx, "checkout", commitB, RuleParserVersion); err != nil ||
		!ok || index.RulesetDigest != newSet.Digest {
		t.Fatalf("new cached index: ok=%v err=%v %+v", ok, err, index)
	}

	if _, err := db.db.ExecContext(ctx,
		`UPDATE rule_index SET rule_json = '{' WHERE commit_sha = ? AND rule_id = 'payment.retry'`, commitB); err != nil {
		t.Fatal(err)
	}
	rebuilt, err := storeB.Load(ctx, refB)
	if err != nil {
		t.Fatalf("Load new revision after index corruption: %v", err)
	}
	if findRule(t, rebuilt, "payment.retry").Hint != "NEW-HINT" {
		t.Fatalf("rebuild restored old revision: %+v", rebuilt.Rules)
	}
}
