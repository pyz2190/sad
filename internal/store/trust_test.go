package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLoadTrustPolicyValidAndRef(t *testing.T) {
	repo := newTestGitRepo(t, "checkout")
	repo.write("README.md", "rules live in a trusted commit\n")
	commit := repo.commit("initial")
	trustPath := filepath.Join(t.TempDir(), "trust.json")
	policy := writeTrustPolicy(t, trustPath, trustedRepo("checkout", repo, commit))

	if policy.Version != TrustConfigVersion || len(policy.Repositories) != 1 {
		t.Fatalf("policy = %+v", policy)
	}
	got := policy.Repositories[0]
	wantRoot, err := canonicalPath(repo.dir)
	if err != nil {
		t.Fatal(err)
	}
	if got.RepoID != "checkout" || got.Root != wantRoot || got.Branch != "main" ||
		got.Commit != strings.ToLower(commit) || got.SyncedAt.IsZero() {
		t.Fatalf("trusted repository = %+v", got)
	}
	ref, ok := policy.Ref("checkout")
	if !ok || ref.RepoID != got.RepoID || ref.Root != got.Root ||
		ref.Commit != got.Commit || !ref.SyncedAt.Equal(got.SyncedAt) {
		t.Fatalf("Ref(checkout) = %+v ok=%v", ref, ok)
	}
	if _, ok := policy.Ref("missing"); ok {
		t.Fatal("Ref returned a missing repository")
	}
}

func TestLoadTrustPolicyResolvesRelativeRoot(t *testing.T) {
	repo := newTestGitRepo(t, "checkout")
	repo.write("README.md", "relative root\n")
	commit := repo.commit("initial")
	configDir := t.TempDir()
	trustPath := filepath.Join(configDir, "trust.json")
	relativeRoot, err := filepath.Rel(configDir, repo.dir)
	if err != nil {
		t.Fatal(err)
	}
	entry := trustedRepo("checkout", repo, commit)
	entry.Root = relativeRoot
	writePolicyJSON(t, trustPath, TrustPolicy{
		Version: TrustConfigVersion, Repositories: []TrustedRepository{entry},
	})
	policy, err := LoadTrustPolicy(trustPath)
	if err != nil {
		t.Fatalf("LoadTrustPolicy: %v", err)
	}
	wantRoot, err := canonicalPath(repo.dir)
	if err != nil {
		t.Fatal(err)
	}
	if policy.Repositories[0].Root != wantRoot {
		t.Fatalf("root = %q, want %q", policy.Repositories[0].Root, wantRoot)
	}
}

func TestLoadTrustPolicyRejectsInvalidFields(t *testing.T) {
	repo := newTestGitRepo(t, "checkout")
	repo.write("README.md", "invalid policy cases\n")
	commit := repo.commit("initial")
	base := trustedRepo("checkout", repo, commit)
	cases := []struct {
		name   string
		mutate func(*TrustPolicy)
	}{
		{"version", func(p *TrustPolicy) { p.Version = 2 }},
		{"no repositories", func(p *TrustPolicy) { p.Repositories = nil }},
		{"empty repo id", func(p *TrustPolicy) { p.Repositories[0].RepoID = "" }},
		{"duplicate repo id", func(p *TrustPolicy) {
			p.Repositories = append(p.Repositories, p.Repositories[0])
		}},
		{"short commit", func(p *TrustPolicy) { p.Repositories[0].Commit = "abc123" }},
		{"missing branch", func(p *TrustPolicy) { p.Repositories[0].Branch = "" }},
		{"zero synced at", func(p *TrustPolicy) { p.Repositories[0].SyncedAt = time.Time{} }},
		{"missing root", func(p *TrustPolicy) { p.Repositories[0].Root = "" }},
		{"nonexistent root", func(p *TrustPolicy) {
			p.Repositories[0].Root = filepath.Join(t.TempDir(), "missing")
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			policy := TrustPolicy{
				Version: TrustConfigVersion, Repositories: []TrustedRepository{base},
			}
			tc.mutate(&policy)
			path := filepath.Join(t.TempDir(), "trust.json")
			writePolicyJSON(t, path, policy)
			if _, err := LoadTrustPolicy(path); err == nil {
				t.Fatal("LoadTrustPolicy accepted invalid policy")
			}
		})
	}
}

func TestLoadTrustPolicyRejectsConfigInsideRepository(t *testing.T) {
	repo := newTestGitRepo(t, "checkout")
	repo.write("README.md", "config inside repo\n")
	commit := repo.commit("initial")
	inside := filepath.Join(repo.dir, "trust.json")
	writePolicyJSON(t, inside, TrustPolicy{
		Version:      TrustConfigVersion,
		Repositories: []TrustedRepository{trustedRepo("checkout", repo, commit)},
	})
	if _, err := LoadTrustPolicy(inside); err == nil || !strings.Contains(err.Error(), "outside repository") {
		t.Fatalf("config inside repo err = %v, want outside-repository error", err)
	}
}

func TestLoadTrustPolicyRejectsUnknownFieldAndTrailingData(t *testing.T) {
	repo := newTestGitRepo(t, "checkout")
	repo.write("README.md", "unknown field\n")
	commit := repo.commit("initial")
	valid := TrustPolicy{
		Version:      TrustConfigVersion,
		Repositories: []TrustedRepository{trustedRepo("checkout", repo, commit)},
	}
	raw, err := json.Marshal(valid)
	if err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{
		"unknown field": strings.Replace(string(raw), `"v":1`, `"v":1,"extra":true`, 1),
		"trailing data": string(raw) + `{}`,
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "trust.json")
			if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := LoadTrustPolicy(path); err == nil {
				t.Fatal("LoadTrustPolicy accepted malformed JSON")
			}
		})
	}
}
