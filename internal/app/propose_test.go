package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pyz2190/sad/internal/gate"
	"github.com/pyz2190/sad/internal/store"
)

type proposeFixture struct {
	t      *testing.T
	ctx    context.Context
	policy *store.TrustPolicy
	ref    store.TrustedRepository
	db     *store.Store
	rules  *store.GitRuleStore
}

func (f *proposeFixture) git(args ...string) string {
	f.t.Helper()
	cmd := exec.Command("git", append([]string{"-C", f.ref.Root}, args...)...)
	output, err := cmd.CombinedOutput()
	if err != nil {
		f.t.Fatalf("git %v: %v\n%s", args, err, output)
	}
	return strings.TrimSpace(string(output))
}

func writeTestFile(t *testing.T, dir, rel, content string) {
	t.Helper()
	path := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func newProposeFixture(t *testing.T) *proposeFixture {
	t.Helper()
	ctx := context.Background()
	repoDir := filepath.Join(t.TempDir(), "checkout")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	f := &proposeFixture{t: t, ctx: ctx}
	f.ref.Root = repoDir
	f.git("init", "-b", "main")
	f.git("config", "user.name", "DevContext Test")
	f.git("config", "user.email", "devcontext@example.invalid")
	f.git("config", "commit.gpgsign", "false")
	f.git("config", "core.autocrlf", "false")

	existing := store.RuleSpec{
		ID: "payment.retry", Owner: "payments", Project: "checkout",
		Kind: "correction", Risk: "medium", Revision: 3,
		ExpiresAt: time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC),
		IncludeAll: []store.ConditionSpec{
			{Field: "path", Op: "prefix", Values: []string{"service/payment/"}},
		},
		NoExclusionsConfirmed: true,
		Evidence:              []string{"review-41"},
		WatchPaths:            []string{"service/payment/charge.go"},
		Suite:                 "payment_valid",
		Hint:                  "Verify the current database before retrying the payment lock.",
	}
	manifest, err := json.Marshal(map[string]any{"v": 1, "rules": []store.RuleSpec{existing}})
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, repoDir, ".devcontext/rules.json", string(manifest))
	writeTestFile(t, repoDir, "docs/reviews/review-42.md", "Review: use the verified postgres retry path.\n")
	writeTestFile(t, repoDir, "service/payment/charge.go", "package payment\n")
	f.git("add", "-A")
	f.git("commit", "--quiet", "-m", "trusted rules and evidence")
	commit := f.git("rev-parse", "HEAD")

	policy := store.TrustPolicy{
		Version: store.TrustConfigVersion,
		Repositories: []store.TrustedRepository{{
			RepoID: "checkout", Root: repoDir, Branch: "main", Commit: commit,
			SyncedAt: time.Date(2026, 12, 20, 3, 0, 0, 0, time.UTC),
		}},
	}
	trustPath := filepath.Join(t.TempDir(), "trust.json")
	raw, err := json.MarshalIndent(policy, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(trustPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.LoadTrustPolicy(trustPath)
	if err != nil {
		t.Fatal(err)
	}
	f.policy = loaded
	f.ref = loaded.Repositories[0]
	f.db, err = store.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.db.Close() })
	if err := f.db.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	f.rules = store.NewGitRuleStore(loaded, store.WithRuleCache(f.db))
	return f
}

func qualifiedProposal() gate.Proposal {
	return gate.Proposal{
		Version: gate.ProposalVersion, Repo: "checkout",
		Source:  gate.Source{Kind: gate.SourceReview, Ref: "review-42"},
		Project: "checkout", Failure: "flaky_db_lock", Operation: "charge",
		Summary: "Retry only when postgres and retry_safe are verified.", Occurrences: 3,
		Rule: store.RuleSpec{
			ID: "payment.retry.v2", Owner: "payments", Project: "checkout",
			Kind: "correction", Risk: "medium", Revision: 4,
			ExpiresAt: time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC),
			IncludeAll: []store.ConditionSpec{
				{Field: "path", Op: "prefix", Values: []string{"service/payment/"}},
				{Field: "stage", Op: "in", Values: []string{"fix_ci", "debug"}},
				{Field: "retry_safe", Op: "eq", Values: []string{"true"}},
			},
			ExcludeAny: []store.ConditionSpec{
				{Field: "runtime.db_engine", Op: "neq", Values: []string{"postgres"}},
			},
			NoExclusionsConfirmed: true,
			Evidence:              []string{"docs/reviews/review-42.md"},
			WatchPaths:            []string{"service/payment/charge.go"},
			Suite:                 "payment_valid",
			Hint:                  "Verify the current database before retrying the payment lock.",
		},
	}
}

func (f *proposeFixture) propose(p gate.Proposal) (ProposeResult, error) {
	return Propose(f.ctx, ProposeDeps{Policy: f.policy, Rules: f.rules, Store: f.db}, p)
}

func TestProposeQualifiedDraftIsNotPublished(t *testing.T) {
	f := newProposeFixture(t)
	ref, ok := f.policy.Ref("checkout")
	if !ok {
		t.Fatal("missing trusted ref")
	}
	before, err := f.rules.Load(f.ctx, ref)
	if err != nil {
		t.Fatal(err)
	}

	result, err := f.propose(qualifiedProposal())
	if err != nil {
		t.Fatal(err)
	}
	if result.Decision.Outcome != gate.OutcomeDraft || result.Decision.Reason != gate.ReasonQualified ||
		result.Decision.DraftID == "" || result.Draft == nil {
		t.Fatalf("decision=%+v draft=%+v", result.Decision, result.Draft)
	}
	draft := result.Draft
	if draft.Status != store.DraftPendingReview || draft.Rule.Owner != "payments" ||
		len(draft.Rule.IncludeAll) != 3 || len(draft.Rule.Evidence) != 1 ||
		draft.Rule.Suite != "payment_valid" || draft.Rule.Digest == "" {
		t.Fatalf("draft template = %+v", draft)
	}
	if draft.Rule.Evidence[0] != "docs/reviews/review-42.md" ||
		draft.Fingerprint != gate.Fingerprint("checkout", "flaky_db_lock", "charge", "Retry only when postgres and retry_safe are verified.") {
		t.Fatalf("draft evidence/fingerprint = %+v", draft)
	}
	got, err := f.db.GetDraft(f.ctx, result.Decision.DraftID)
	if err != nil || got.Rule.ID != "payment.retry.v2" || got.Status != store.DraftPendingReview {
		t.Fatalf("GetDraft = %+v err=%v", got, err)
	}
	drafts, err := f.db.ListDrafts(f.ctx, "checkout")
	if err != nil || len(drafts) != 1 {
		t.Fatalf("drafts = %+v err=%v", drafts, err)
	}

	after, err := f.rules.Load(f.ctx, ref)
	if err != nil {
		t.Fatal(err)
	}
	if after.Digest != before.Digest || len(after.Rules) != len(before.Rules) {
		t.Fatalf("draft changed trusted rules: before=%q after=%q", before.Digest, after.Digest)
	}
	for _, rule := range after.Rules {
		if rule.ID == "payment.retry.v2" {
			t.Fatal("unreviewed draft entered the trusted RuleStore")
		}
	}
	records, err := f.db.ListProposalGate(f.ctx, "checkout")
	if err != nil || len(records) != 1 || records[0].Outcome != string(gate.OutcomeDraft) ||
		records[0].DraftID != draft.ID || records[0].Fingerprint != draft.Fingerprint {
		t.Fatalf("gate records = %+v err=%v", records, err)
	}
}

func TestProposeMissingEvidenceNeedsEvidence(t *testing.T) {
	f := newProposeFixture(t)
	proposal := qualifiedProposal()
	proposal.Rule.Evidence = nil
	result, err := f.propose(proposal)
	if err != nil {
		t.Fatal(err)
	}
	if result.Decision.Outcome != gate.OutcomeNeedsEvidence ||
		result.Decision.Reason != gate.ReasonMissingEvidence || result.Draft != nil {
		t.Fatalf("decision=%+v draft=%+v", result.Decision, result.Draft)
	}
	if drafts, err := f.db.ListDrafts(f.ctx, "checkout"); err != nil || len(drafts) != 0 {
		t.Fatalf("drafts=%+v err=%v", drafts, err)
	}

	proposal = qualifiedProposal()
	proposal.Rule.Evidence = []string{"docs/reviews/missing.md"}
	result, err = f.propose(proposal)
	if err != nil {
		t.Fatal(err)
	}
	if result.Decision.Outcome != gate.OutcomeNeedsEvidence ||
		result.Decision.Reason != gate.ReasonEvidenceNotFound {
		t.Fatalf("missing evidence decision=%+v", result.Decision)
	}
	records, err := f.db.ListProposalGate(f.ctx, "checkout")
	if err != nil || len(records) != 2 ||
		records[1].Outcome != string(gate.OutcomeNeedsEvidence) ||
		records[1].Reason != string(gate.ReasonEvidenceNotFound) {
		t.Fatalf("gate records=%+v err=%v", records, err)
	}
}

func TestProposeDuplicateLinksOriginalRule(t *testing.T) {
	f := newProposeFixture(t)
	first, err := f.propose(qualifiedProposal())
	if err != nil || first.Decision.Outcome != gate.OutcomeDraft || first.Draft == nil {
		t.Fatalf("first decision=%+v err=%v", first.Decision, err)
	}
	secondProposal := qualifiedProposal()
	secondProposal.Summary = "retry   only when postgres and retry_safe are verified."
	secondProposal.Source.Ref = "review-43"
	secondProposal.Rule.Hint = "A different wording for the same handling summary."
	second, err := f.propose(secondProposal)
	if err != nil {
		t.Fatal(err)
	}
	if second.Decision.Outcome != gate.OutcomeDuplicate ||
		second.Decision.Reason != gate.ReasonDuplicate ||
		second.Decision.DuplicateOf != first.Draft.Rule.ID ||
		second.Decision.DraftID != first.Draft.ID || second.Draft != nil {
		t.Fatalf("second decision=%+v", second.Decision)
	}
	if drafts, err := f.db.ListDrafts(f.ctx, "checkout"); err != nil || len(drafts) != 1 {
		t.Fatalf("drafts=%+v err=%v", drafts, err)
	}
	records, err := f.db.ListProposalGate(f.ctx, "checkout")
	if err != nil || len(records) != 2 ||
		records[1].Outcome != string(gate.OutcomeDuplicate) ||
		records[1].DuplicateOf != "payment.retry.v2" {
		t.Fatalf("gate records=%+v err=%v", records, err)
	}
}

func TestProposeOneOffNoiseIsArchived(t *testing.T) {
	f := newProposeFixture(t)
	proposal := qualifiedProposal()
	proposal.Occurrences = 1
	result, err := f.propose(proposal)
	if err != nil {
		t.Fatal(err)
	}
	if result.Decision.Outcome != gate.OutcomeArchived ||
		result.Decision.Reason != gate.ReasonOneOffNoise || result.Draft != nil {
		t.Fatalf("decision=%+v draft=%+v", result.Decision, result.Draft)
	}
	if drafts, err := f.db.ListDrafts(f.ctx, "checkout"); err != nil || len(drafts) != 0 {
		t.Fatalf("drafts=%+v err=%v", drafts, err)
	}
	records, err := f.db.ListProposalGate(f.ctx, "checkout")
	if err != nil || len(records) != 1 || records[0].Outcome != string(gate.OutcomeArchived) {
		t.Fatalf("gate records=%+v err=%v", records, err)
	}
}

func TestProposeRejectsUnauthorizedRepoAndReference(t *testing.T) {
	f := newProposeFixture(t)
	unauthorized := qualifiedProposal()
	unauthorized.Repo = "other-repo"
	result, err := f.propose(unauthorized)
	if err != nil {
		t.Fatal(err)
	}
	if result.Decision.Outcome != gate.OutcomeRejected ||
		result.Decision.Reason != gate.ReasonUnauthorizedRepo {
		t.Fatalf("unauthorized repo decision=%+v", result.Decision)
	}

	for _, evidence := range []string{"../outside.md", "/etc/passwd", "C:/Windows/win.ini"} {
		proposal := qualifiedProposal()
		proposal.Rule.Evidence = []string{evidence}
		result, err := f.propose(proposal)
		if err != nil {
			t.Fatal(err)
		}
		if result.Decision.Outcome != gate.OutcomeRejected ||
			result.Decision.Reason != gate.ReasonUnauthorizedRef || result.Draft != nil {
			t.Fatalf("evidence %q decision=%+v", evidence, result.Decision)
		}
	}
}

func TestProposeRejectsIllegalOperatorAndExecutableContent(t *testing.T) {
	f := newProposeFixture(t)
	illegal := qualifiedProposal()
	illegal.Rule.IncludeAll[0].Op = "glob"
	result, err := f.propose(illegal)
	if err != nil {
		t.Fatal(err)
	}
	if result.Decision.Outcome != gate.OutcomeRejected ||
		result.Decision.Reason != gate.ReasonIllegalOperator {
		t.Fatalf("illegal operator decision=%+v", result.Decision)
	}

	executable := qualifiedProposal()
	executable.Rule.Hint = "<script>alert(1)</script>"
	result, err = f.propose(executable)
	if err != nil {
		t.Fatal(err)
	}
	if result.Decision.Outcome != gate.OutcomeRejected ||
		result.Decision.Reason != gate.ReasonExecutableContent {
		t.Fatalf("executable decision=%+v", result.Decision)
	}
	if drafts, err := f.db.ListDrafts(f.ctx, "checkout"); err != nil || len(drafts) != 0 {
		t.Fatalf("rejected proposals created drafts: %+v err=%v", drafts, err)
	}
}

func TestDecodeProposalStrictness(t *testing.T) {
	raw, err := json.Marshal(qualifiedProposal())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeProposal(strings.NewReader(string(raw))); err != nil {
		t.Fatalf("valid proposal rejected: %v", err)
	}
	unknown := strings.Replace(string(raw), `"v":1`, `"v":1,"extra":true`, 1)
	_, err = DecodeProposal(strings.NewReader(unknown))
	var decodeErr *gate.DecodeError
	if !errors.As(err, &decodeErr) || decodeErr.Reason != gate.ReasonUnknownField {
		t.Fatalf("unknown field err = %v, want unknown_field", err)
	}
	duplicate := strings.Replace(string(raw), `"v":1`, `"v":1,"v":1`, 1)
	_, err = DecodeProposal(strings.NewReader(duplicate))
	if !errors.As(err, &decodeErr) || decodeErr.Reason != gate.ReasonDuplicateKey {
		t.Fatalf("duplicate key err = %v, want duplicate_key", err)
	}
	if _, err := DecodeProposal(strings.NewReader(`{"v":1} {}`)); err == nil {
		t.Fatal("trailing data was accepted")
	}
	if _, err := DecodeProposal(strings.NewReader(strings.Repeat(" ", maxProposalBytes+1))); err == nil {
		t.Fatal("oversized proposal was accepted")
	}
}
