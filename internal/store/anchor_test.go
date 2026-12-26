package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/pyz2190/sad/internal/domain"
)

func syncedRepo(t *testing.T) (*testGitRepo, *GitRuleStore, domain.TrustedRef) {
	t.Helper()
	repo, _ := newRulesRepo(t, "PINNED")
	repo.write("review-41", "reviewed")
	pin := repo.commit("add evidence")
	policy := writeTrustPolicy(t, filepath.Join(t.TempDir(), "trust.json"), trustedRepo("checkout", repo, pin))
	ref, _ := policy.Ref("checkout")
	db, _ := newMigratedTest(t)
	g := NewGitRuleStore(policy, WithRuleCache(db))
	if summary, err := g.SyncVerified(context.Background(), ref, ref.SyncedAt); err != nil || summary.Active != 2 {
		t.Fatalf("sync: %+v %v", summary, err)
	}
	return repo, g, ref
}

func TestAnchoredReadValidatesWarmAndEmptyIndex(t *testing.T) {
	ctx := context.Background()
	repo, g, ref := syncedRepo(t)
	trust := g.policy.Repositories[0]
	repo.write(RulesManifestPath, validRulesManifest("UNREVIEWED"))
	for _, query := range []string{"", "UPDATE rule_index SET rule_json='{}'", "DELETE FROM rule_index"} {
		if query != "" {
			if _, err := g.cache.db.Exec(query); err != nil {
				t.Fatal(err)
			}
		}
		set, ok := g.fromAnchor(ctx, trust, ref)
		if !ok || findRule(t, set, "payment.retry").Hint != "PINNED" {
			t.Fatalf("unexpected pinned rules after %q, ok=%v", query, ok)
		}
		if cached, ok := g.loadCached(ctx, ref); !ok || cached.Digest != set.Digest {
			t.Fatal("index was not restored")
		}
	}
	other := ref
	other.Root = t.TempDir()
	if _, err := g.LoadActive(ctx, other); !errors.Is(err, ErrUntrusted) {
		t.Fatalf("wrong repository: %v", err)
	}
	other = ref
	other.SyncedAt = ref.SyncedAt.Add(time.Hour)
	if set, err := g.LoadActive(ctx, other); err != nil || !set.Ref.SyncedAt.Equal(ref.SyncedAt) {
		t.Fatalf("caller changed sync time: %v", err)
	}
	if _, err := g.SyncVerified(ctx, other, other.SyncedAt); !errors.Is(err, ErrUntrusted) {
		t.Fatalf("accepted caller's sync time: %v", err)
	}
	repo.git("update-ref", "-d", "refs/heads/main")
	if _, err := g.LoadActive(ctx, ref); !errors.Is(err, ErrUntrusted) {
		t.Fatalf("deleted branch served cached rules: %v", err)
	}
}

func TestAnchoredReadFallsBackToGit(t *testing.T) {
	ctx := context.Background()
	for _, change := range []string{"config", "packed", "older-pin", "broken-anchor"} {
		t.Run(change, func(t *testing.T) {
			repo, g, ref := syncedRepo(t)
			switch change {
			case "config":
				repo.git("config", "user.name", "updated")
			case "packed":
				repo.git("pack-refs", "--all")
			case "older-pin":
				repo.write(RulesManifestPath, validRulesManifest("NEWER"))
				repo.commit("advance branch")
			case "broken-anchor":
				if _, err := g.cache.db.Exec("UPDATE repo_state SET git_anchor='invalid'"); err != nil {
					t.Fatal(err)
				}
			}
			if _, ok := g.fromAnchor(ctx, g.policy.Repositories[0], ref); ok {
				t.Fatal("reused an ineligible anchor")
			}
			set, err := g.LoadActive(ctx, ref)
			if err != nil || findRule(t, set, "payment.retry").Hint != "PINNED" {
				t.Fatalf("Git fallback: %v", err)
			}
		})
	}
}

func TestSyncRequiresCommittedEvidence(t *testing.T) {
	repo, pin := newRulesRepo(t, "MISSING")
	repo.write("review-41", "uncommitted")
	p := writeTrustPolicy(t, filepath.Join(t.TempDir(), "trust.json"), trustedRepo("checkout", repo, pin))
	ref, _ := p.Ref("checkout")
	db, _ := newMigratedTest(t)
	g := NewGitRuleStore(p, WithRuleCache(db))
	if _, err := g.SyncVerified(context.Background(), ref, ref.SyncedAt); !errors.Is(err, ErrEvidenceMissing) {
		t.Fatalf("missing evidence: %v", err)
	}
	var count int
	if err := db.db.QueryRow("SELECT count(*) FROM repo_state").Scan(&count); err != nil || count != 0 {
		t.Fatalf("invalid activation: %d %v", count, err)
	}
}

func TestLooseObjectValidatesIdentityTypeAndSize(t *testing.T) {
	repo, pin := newRulesRepo(t, "PINNED")
	objects := filepath.Join(repo.dir, ".git", "objects")
	blob := repo.git("rev-parse", pin+":"+RulesManifestPath)
	if _, ok := looseObject(objects, blob, "commit", 1<<20); ok {
		t.Fatal("accepted blob as commit")
	}
	if _, ok := looseObject(objects, blob, "blob", 8); ok {
		t.Fatal("accepted oversized payload")
	}
	// Store a different valid object under the expected name.
	src := filepath.Join(objects, pin[:2], pin[2:])
	objects = t.TempDir()
	dst := filepath.Join(objects, blob[:2], blob[2:])
	raw := smallRegular(src, 1<<20)
	if len(raw) == 0 {
		t.Fatal("missing commit")
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if _, ok := looseObject(objects, blob, "commit", 1<<20); ok {
		t.Fatal("accepted commit with wrong object ID")
	}
}

func TestMigrationKeepsPauseWithoutTrustingOldIndex(t *testing.T) {
	db := openTest(t, filepath.Join(t.TempDir(), "state.sqlite"))
	for _, migration := range migrations[:5] {
		if _, err := db.db.Exec(migration); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.db.Exec("PRAGMA user_version=5; INSERT INTO repo_state(repo_id,paused,synced_at,updated_at) VALUES('checkout',1,'','')"); err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	var anchor string
	var paused int
	if err := db.db.QueryRow("SELECT git_anchor,paused FROM repo_state WHERE repo_id='checkout'").Scan(&anchor, &paused); err != nil || anchor != "" || paused != 1 {
		t.Fatalf("unexpected migrated state %q %d %v", anchor, paused, err)
	}
}
