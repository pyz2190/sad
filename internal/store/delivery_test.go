package store

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/pyz2190/sad/internal/domain"
)

func testRule(t *testing.T, id string, revision uint64, hint string) domain.Rule {
	t.Helper()
	rule, err := BuildRule(RuleSpec{
		ID: id, Owner: "payments", Project: "checkout", Kind: "correction", Risk: "medium",
		Revision: revision,
		IncludeAll: []ConditionSpec{
			{Field: "stage", Op: "eq", Values: []string{"fix_ci"}},
		},
		NoExclusionsConfirmed: true,
		Suite:                 "payment_valid",
		Hint:                  hint,
	})
	if err != nil {
		t.Fatalf("BuildRule(%s): %v", id, err)
	}
	return rule
}

func testRuleSet(ref domain.TrustedRef, rules ...domain.Rule) domain.RuleSet {
	return domain.RuleSet{Ref: ref, Digest: digestRuleSet(rules), Rules: rules}
}

func TestActivateRulesAndRevokeOldRevision(t *testing.T) {
	ctx := context.Background()
	s, _ := newMigratedTest(t)
	t0 := time.Date(2026, 12, 20, 3, 0, 0, 0, time.UTC)
	refA := domain.TrustedRef{
		RepoID: "checkout", Root: "D:/repo", Commit: strings.Repeat("a", 40), SyncedAt: t0,
	}
	rule1A := testRule(t, "payment.retry", 3, "old revision")
	rule2 := testRule(t, "cache.warm", 1, "cache hint")
	setA := testRuleSet(refA, rule1A, rule2)
	summary, err := s.ActivateRules(ctx, refA, setA, t0)
	if err != nil {
		t.Fatal(err)
	}
	if summary.Active != 2 || summary.Revoked != 0 {
		t.Fatalf("summary A = %+v", summary)
	}
	state, err := s.GetRepoState(ctx, "checkout")
	if err != nil {
		t.Fatal(err)
	}
	if state.Paused || state.ActiveCommit != refA.Commit || state.RulesetDigest != setA.Digest ||
		!state.SyncedAt.Equal(t0) {
		t.Fatalf("state A = %+v", state)
	}
	active, err := s.GetActiveRule(ctx, "checkout", "payment.retry")
	if err != nil || active.Revision != 3 || active.RuleDigest != rule1A.Digest || active.State != RuleActive {
		t.Fatalf("active rule A = %+v err=%v", active, err)
	}

	refB := domain.TrustedRef{
		RepoID: "checkout", Root: "D:/repo", Commit: strings.Repeat("b", 40), SyncedAt: t0.Add(time.Hour),
	}
	rule1B := testRule(t, "payment.retry", 4, "new revision")
	setB := testRuleSet(refB, rule1B, rule2)
	summary, err = s.ActivateRules(ctx, refB, setB, t0.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if summary.Active != 2 || summary.Revoked != 1 {
		t.Fatalf("summary B = %+v", summary)
	}
	active, err = s.GetActiveRule(ctx, "checkout", "payment.retry")
	if err != nil || active.Revision != 4 || active.RuleDigest != rule1B.Digest {
		t.Fatalf("active rule B = %+v err=%v", active, err)
	}
	states, err := s.ListRuleStates(ctx, "checkout")
	if err != nil {
		t.Fatal(err)
	}
	revokedOld := false
	for _, item := range states {
		if item.RuleID == "payment.retry" && item.Revision == 3 &&
			item.RuleDigest == rule1A.Digest && item.State == RuleRevoked {
			revokedOld = true
		}
	}
	if !revokedOld {
		t.Fatalf("old revision was not retained as revoked: %+v", states)
	}

	// Replaying the old cached rule set must not restore the revoked revision.
	if _, err := s.ActivateRules(ctx, refA, setA, t0.Add(2*time.Hour)); !errors.Is(err, ErrRevokedRevision) {
		t.Fatalf("old set activation err = %v, want ErrRevokedRevision", err)
	}
	state, err = s.GetRepoState(ctx, "checkout")
	if err != nil || state.ActiveCommit != refB.Commit || state.RulesetDigest != setB.Digest {
		t.Fatalf("state changed by rejected activation: %+v err=%v", state, err)
	}
	active, err = s.GetActiveRule(ctx, "checkout", "payment.retry")
	if err != nil || active.Revision != 4 || active.RuleDigest != rule1B.Digest {
		t.Fatalf("active rule changed by rejected activation: %+v err=%v", active, err)
	}
}

func TestSetPausedPersistsAcrossActivation(t *testing.T) {
	ctx := context.Background()
	s, _ := newMigratedTest(t)
	if err := s.SetPaused(ctx, "checkout", true); err != nil {
		t.Fatal(err)
	}
	state, err := s.GetRepoState(ctx, "checkout")
	if err != nil || !state.Paused || state.ActiveCommit != "" {
		t.Fatalf("state after pause = %+v err=%v", state, err)
	}
	ref := domain.TrustedRef{
		RepoID: "checkout", Root: "D:/repo", Commit: strings.Repeat("a", 40),
		SyncedAt: time.Date(2026, 12, 20, 3, 0, 0, 0, time.UTC),
	}
	set := testRuleSet(ref, testRule(t, "payment.retry", 3, "hint"))
	if _, err := s.ActivateRules(ctx, ref, set, ref.SyncedAt); err != nil {
		t.Fatal(err)
	}
	state, err = s.GetRepoState(ctx, "checkout")
	if err != nil || !state.Paused || state.ActiveCommit != ref.Commit {
		t.Fatalf("pause was not preserved: %+v err=%v", state, err)
	}
	if err := s.SetPaused(ctx, "checkout", false); err != nil {
		t.Fatal(err)
	}
	state, err = s.GetRepoState(ctx, "checkout")
	if err != nil || state.Paused {
		t.Fatalf("state after resume = %+v err=%v", state, err)
	}
}

func TestActivateRulesIsAtomicOnFailure(t *testing.T) {
	ctx := context.Background()
	s, _ := newMigratedTest(t)
	t0 := time.Date(2026, 12, 20, 3, 0, 0, 0, time.UTC)
	refA := domain.TrustedRef{
		RepoID: "checkout", Root: "D:/repo", Commit: strings.Repeat("a", 40), SyncedAt: t0,
	}
	ruleA := testRule(t, "payment.retry", 3, "old revision")
	setA := testRuleSet(refA, ruleA)
	if _, err := s.ActivateRules(ctx, refA, setA, t0); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `
		CREATE TRIGGER fail_switch BEFORE INSERT ON rule_state
		WHEN NEW.rule_id = 'new.rule'
		BEGIN SELECT RAISE(ABORT, 'injected switch failure'); END`); err != nil {
		t.Fatal(err)
	}

	refB := domain.TrustedRef{
		RepoID: "checkout", Root: "D:/repo", Commit: strings.Repeat("b", 40), SyncedAt: t0.Add(time.Hour),
	}
	ruleB := testRule(t, "payment.retry", 4, "new revision")
	newRule := testRule(t, "new.rule", 1, "new rule")
	setB := testRuleSet(refB, ruleB, newRule)
	if _, err := s.ActivateRules(ctx, refB, setB, t0.Add(time.Hour)); err == nil {
		t.Fatal("ActivateRules succeeded despite injected trigger failure")
	}
	state, err := s.GetRepoState(ctx, "checkout")
	if err != nil || state.ActiveCommit != refA.Commit || state.RulesetDigest != setA.Digest {
		t.Fatalf("state after failed switch = %+v err=%v", state, err)
	}
	active, err := s.GetActiveRule(ctx, "checkout", "payment.retry")
	if err != nil || active.Revision != 3 || active.RuleDigest != ruleA.Digest {
		t.Fatalf("active rule after failed switch = %+v err=%v", active, err)
	}
	if _, err := s.GetActiveRule(ctx, "checkout", "new.rule"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("half-activated new rule err = %v, want ErrNotFound", err)
	}
}
