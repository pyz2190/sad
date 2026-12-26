package evaluation

import (
	"context"
	"fmt"
	"strings"

	"github.com/pyz2190/sad/internal/builder"
	"github.com/pyz2190/sad/internal/domain"
)

type Checker struct {
	Root string
	// Supplied by the trusted runner only, never read from a candidate commit.
	Approval  string
	L2Binding string
}

var _ domain.Evaluator = Checker{}

type Comparison struct {
	Case, Rule    string
	Given         map[string]string
	Expected      domain.Action
	Before, After Outcome
	Generated     bool
}
type Result struct {
	domain.Report
	Binding                                    string
	ProtectedCases, AddedCases, GeneratedCases int
	NeedsL2, NeedsReview                       bool
	Changes                                    []Change
	Comparisons                                []Comparison
}

func (r Result) Passed() bool {
	return r.L1 == domain.Pass && (!r.NeedsL2 || r.L2 == domain.Pass)
}

func (c Checker) Check(ctx context.Context, rev domain.Revision, suite domain.Suite) (domain.Report, error) {
	r, err := c.Compare(ctx, rev, suite)
	return r.Report, err
}

func (c Checker) Compare(ctx context.Context, rev domain.Revision, suite domain.Suite) (Result, error) {
	r := Result{Report: domain.Report{Revision: rev, L1: domain.Invalid, L2: domain.NotRun, L3: domain.NotRun, CheckerVersion: "checkout-v1@" + rev.BaseCommit}}
	if rev.RepoID == "" || c.Root == "" {
		return r, fmt.Errorf("repository required")
	}
	v := view{ctx, c.Root}
	base, err := v.tree(rev.BaseCommit)
	if err != nil {
		return r, err
	}
	head, err := v.tree(rev.HeadCommit)
	if err != nil {
		return r, err
	}
	path := manifestPath
	if _, ok := base[samplePath]; ok {
		path = samplePath
	}
	if err := validateTrees(base, head, path); err != nil {
		return r, err
	}
	before, err := v.read(base, path)
	if err != nil {
		return r, err
	}
	after, err := v.read(head, path)
	if err != nil {
		return r, err
	}
	old, err := Rules(before)
	if err != nil {
		return r, err
	}
	next, err := Rules(after)
	if err != nil {
		return r, err
	}
	r.RulesetDigest = builder.Hash(next)
	raw, err := v.read(base, fixturePath)
	if err != nil {
		return r, err
	}
	var fixture map[string]string
	if err := decode(raw, &fixture); err != nil {
		return r, err
	}
	protectedCases, err := v.cases(base, base)
	if err != nil {
		return r, err
	}
	cases, err := v.cases(base, head)
	if err != nil {
		return r, err
	}
	cases = append(cases, suite.Cases...)
	r.ProtectedCases = len(protectedCases)
	r.AddedCases = len(cases) - r.ProtectedCases
	r.SuiteDigest = builder.Hash([]any{suite.ID, fixture, cases})
	if suite.Digest != "" && suite.Digest != r.SuiteDigest {
		return r, fmt.Errorf("unexpected suite digest")
	}
	r.Binding = builder.Hash([]any{rev, r.RulesetDigest, r.SuiteDigest, r.CheckerVersion})
	var probes []probe
	r.Changes, probes, r.NeedsL2, err = changes(old, next)
	if err != nil {
		return r, err
	}
	r.GeneratedCases = len(probes)
	seen := map[string]bool{}
	for _, tc := range cases {
		if ctx.Err() != nil {
			return r, ctx.Err()
		}
		if tc.ID == "" || seen[tc.ID] || tc.Fixture != "payment_valid" || tc.Given == nil {
			return r, fmt.Errorf("invalid or duplicate case %q", tc.ID)
		}
		seen[tc.ID] = true
		switch tc.ExpectedAction {
		case domain.Apply, domain.Caution, domain.Abstain:
		default:
			return r, fmt.Errorf("invalid expectation for %q", tc.ID)
		}
		s, err := input(ctx, fixture, tc.Given)
		if err != nil {
			return r, err
		}
		a, b := outcome(ctx, old, s, Target), outcome(ctx, next, s, Target)
		r.Comparisons = append(r.Comparisons, Comparison{tc.ID, Target, tc.Given, tc.ExpectedAction, a, b, false})
		reason := ""
		if b.Action != tc.ExpectedAction {
			reason = "unexpected action"
		}
		if tc.ID == "C48" && len(b.Shown) != 0 {
			reason = "C48 requires an empty delivery"
		}
		for _, word := range tc.ForbiddenContent {
			if word == "" || strings.Contains(b.Text, word) {
				reason = "forbidden content"
			}
		}
		if reason != "" {
			r.Findings = append(r.Findings, domain.Finding{CaseID: tc.ID, Reason: reason, Expected: tc.ExpectedAction, Actual: b.Action})
		}
	}
	for i, p := range probes {
		s, err := input(ctx, fixture, p.given)
		if err != nil {
			return r, err
		}
		a, b := outcome(ctx, old, s, p.rule), outcome(ctx, next, s, p.rule)
		id := fmt.Sprintf("boundary-%03d", i+1)
		r.Comparisons = append(r.Comparisons, Comparison{id, p.rule, p.given, "", a, b, true})
		if a.Truth != b.Truth || a.Action != b.Action {
			reason := "changed boundary"
			if b.Truth == "true" && a.Truth != "true" {
				reason = "new match: independent expectation required"
			}
			r.Findings = append(r.Findings, domain.Finding{CaseID: id, Reason: reason, Actual: b.Action})
		}
	}
	if err := ctx.Err(); err != nil {
		return r, err
	}
	r.L1 = domain.Pass
	r.NeedsReview = len(r.Changes) > 0
	if r.NeedsReview && c.Approval != r.Binding {
		r.L1 = domain.Inconclusive
	}
	for _, f := range r.Findings {
		if f.Expected != "" {
			r.L1 = domain.Fail
			break
		}
	}
	if c.L2Binding == r.Binding {
		r.L2 = domain.Pass
		r.EvidenceRefs = append(r.EvidenceRefs, "l2:"+r.Binding)
	}
	if c.Approval == r.Binding {
		r.EvidenceRefs = append(r.EvidenceRefs, "review:"+r.Binding)
	}
	return r, nil
}
