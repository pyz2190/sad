package gate

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/pyz2190/sad/internal/store"
)

func validProposal() Proposal {
	return Proposal{
		Version: ProposalVersion, Repo: "checkout",
		Source:  Source{Kind: SourceReview, Ref: "review-42"},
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
			IncludeAny: []store.ConditionSpec{
				{Field: "stack_tag", Op: "eq", Values: []string{"retry_transaction"}},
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

func TestValidateProposalQualified(t *testing.T) {
	proposal := validProposal()
	rule, rejection := Validate(proposal)
	if rejection != nil {
		t.Fatalf("Validate rejected qualified proposal: %+v", rejection)
	}
	if rule.ID != "payment.retry.v2" || rule.Owner != "payments" || rule.Suite != "payment_valid" ||
		rule.Digest == "" || len(rule.IncludeAll) != 3 || len(rule.Evidence) != 1 {
		t.Fatalf("normalized rule = %+v", rule)
	}
}

func TestValidateProposalRejectsMissingFields(t *testing.T) {
	cases := map[string]func(*Proposal){
		"version":         func(p *Proposal) { p.Version = 2 },
		"repo":            func(p *Proposal) { p.Repo = "" },
		"source kind":     func(p *Proposal) { p.Source.Kind = "chat" },
		"source ref":      func(p *Proposal) { p.Source.Ref = "" },
		"project":         func(p *Proposal) { p.Project = "" },
		"failure":         func(p *Proposal) { p.Failure = "" },
		"operation":       func(p *Proposal) { p.Operation = "" },
		"summary":         func(p *Proposal) { p.Summary = "" },
		"occurrences":     func(p *Proposal) { p.Occurrences = 0 },
		"rule owner":      func(p *Proposal) { p.Rule.Owner = "" },
		"rule suite":      func(p *Proposal) { p.Rule.Suite = "" },
		"rule project":    func(p *Proposal) { p.Rule.Project = "other" },
		"rule revision":   func(p *Proposal) { p.Rule.Revision = 0 },
		"empty hint":      func(p *Proposal) { p.Rule.Hint = "" },
		"bad condition":   func(p *Proposal) { p.Rule.IncludeAll[0].Op = "glob" },
		"bad value count": func(p *Proposal) { p.Rule.IncludeAll[2].Values = []string{"true", "false"} },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			proposal := validProposal()
			mutate(&proposal)
			_, rejection := Validate(proposal)
			if rejection == nil || rejection.Outcome != OutcomeRejected {
				t.Fatalf("Validate decision = %+v, want rejected", rejection)
			}
		})
	}
}

func TestValidateProposalRejectsExecutableContent(t *testing.T) {
	for name, mutate := range map[string]func(*Proposal){
		"script hint":      func(p *Proposal) { p.Rule.Hint = "<script>alert(1)</script>" },
		"shell summary":    func(p *Proposal) { p.Summary = "$(rm -rf /tmp/x)" },
		"backtick summary": func(p *Proposal) { p.Summary = "run `whoami` now" },
		"control char":     func(p *Proposal) { p.Rule.Hint = "bad\x00hint" },
	} {
		t.Run(name, func(t *testing.T) {
			proposal := validProposal()
			mutate(&proposal)
			_, rejection := Validate(proposal)
			if rejection == nil || rejection.Reason != ReasonExecutableContent {
				t.Fatalf("Validate decision = %+v, want executable_content", rejection)
			}
		})
	}
}

func TestFingerprintNormalizesWhitespaceAndCase(t *testing.T) {
	a := Fingerprint(" Checkout ", "Flaky_DB_Lock", "charge", "Retry   only after verifying")
	b := Fingerprint("checkout", "flaky_db_lock", "charge", "retry only after verifying")
	if a != b || !strings.HasPrefix(a, "sha256:") {
		t.Fatalf("fingerprints differ: %q vs %q", a, b)
	}
	for _, other := range []string{
		Fingerprint("other", "flaky_db_lock", "charge", "retry only after verifying"),
		Fingerprint("checkout", "other", "charge", "retry only after verifying"),
		Fingerprint("checkout", "flaky_db_lock", "other", "retry only after verifying"),
		Fingerprint("checkout", "flaky_db_lock", "charge", "other"),
	} {
		if other == a {
			t.Fatalf("fingerprint ignored a dedupe dimension: %q", other)
		}
	}
}

func TestCheckDuplicateKeys(t *testing.T) {
	if err := CheckDuplicateKeys([]byte(`{"v":1,"rule":{"id":"x","values":["a","b"]}}`)); err != nil {
		t.Fatalf("valid JSON rejected: %v", err)
	}
	for name, raw := range map[string]string{
		"top":    `{"v":1,"v":2}`,
		"nested": `{"rule":{"id":"x","id":"y"}}`,
		"array":  `{"rules":[{"id":"x","id":"y"}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			err := CheckDuplicateKeys([]byte(raw))
			var decodeErr *DecodeError
			if !errors.As(err, &decodeErr) || decodeErr.Reason != ReasonDuplicateKey {
				t.Fatalf("err = %v, want duplicate_key", err)
			}
		})
	}
}
