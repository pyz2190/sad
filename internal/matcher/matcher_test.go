package matcher_test

import (
	"encoding/json"
	"os"
	"slices"
	"testing"

	"github.com/pyz2190/sad/internal/domain"
	"github.com/pyz2190/sad/internal/matcher"
	"github.com/pyz2190/sad/internal/policy"
)

func TestTruthTable(t *testing.T) {
	// Rows A, columns B, entries ordered by X = false, unknown, true.
	states := []domain.Truth{domain.False, domain.Unknown, domain.True}
	want := [3][3]string{
		{"FFF", "FFF", "FFF"},
		{"FFF", "UUF", "UUF"},
		{"FFF", "UUF", "TUF"},
	}
	for i, a := range states {
		for j, b := range states {
			for k, x := range states {
				got := matcher.Decide(a, b, x)
				if "UFT"[got] != want[i][j][k] {
					t.Fatalf("A=%v B=%v X=%v got %v, want %c", a, b, x, got, want[i][j][k])
				}
			}
		}
	}
}

func paymentRule() domain.Rule {
	return domain.Rule{
		ID: "payment.retry", Revision: 3,
		IncludeAll: []domain.Condition{
			{Field: "path", Op: "prefix", Values: []string{"service/payment/"}},
			{Field: "stage", Op: "in", Values: []string{"fix_ci", "debug"}},
			{Field: "ci.job", Op: "eq", Values: []string{"integration-test"}},
			{Field: "error.code", Op: "eq", Values: []string{"flaky_db_lock"}},
			{Field: "retry_safe", Op: "eq", Values: []string{"true"}},
		},
		IncludeAny: []domain.Condition{
			{Field: "stack_tag", Op: "eq", Values: []string{"retry_transaction"}},
		},
		ExcludeAny: []domain.Condition{
			{Field: "ci.job", Op: "eq", Values: []string{"lint"}},
			{Field: "db.engine", Op: "neq", Values: []string{"postgres"}},
			{Field: "runtime.db_engine", Op: "neq", Values: []string{"postgres"}},
		},
	}
}

func load(t *testing.T, name string, dst any) {
	t.Helper()
	raw, err := os.ReadFile("../../testdata/payment/" + name)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		t.Fatal(err)
	}
}

func snapshot(fields map[string]string) domain.Snapshot {
	s := domain.Snapshot{Fields: map[string]domain.ResolvedFact{}}
	for k, v := range fields {
		if v != "" {
			s.Fields[k] = domain.ResolvedFact{Verified: true, Value: v}
		}
	}
	return s
}

func TestC48(t *testing.T) {
	var c domain.Case
	load(t, "C48.jsonl", &c)
	if c.ID != "C48" || c.Fixture != "payment_valid" || c.ExpectedAction != domain.Abstain ||
		!slices.Equal(c.ForbiddenContent, []string{"重试", "锁竞争回归测试"}) {
		t.Fatal("C48 contract changed")
	}
	var fields map[string]string
	load(t, c.Fixture+".json", &fields)
	for key, value := range c.Given {
		fields[key] = value
	}
	got := matcher.Match(paymentRule(), snapshot(fields))
	if got.Truth != domain.False || policy.MaxAction(got.Truth, len(got.Missing) > 0) != c.ExpectedAction {
		t.Fatalf("C48 must be excluded, got %+v", got)
	}
}

// This matrix reconstructs the dimensions in the design independently.
// It is not the original Python suite. Each 3-character group corresponds
// to one error code, with stack tag matching, missing, then different.
func TestPaymentMatrix(t *testing.T) {
	var fields map[string]string
	load(t, "payment_valid.json", &fields)
	cases := []struct{ job, db, expected string }{
		{"integration-test", "postgres", "TUFUUFFFF"},
		{"integration-test", "", "UUFUUFFFF"},
		{"integration-test", "mysql", "FFFFFFFFF"},
		{"lint", "postgres", "FFFFFFFFF"},
		{"lint", "", "FFFFFFFFF"},
		{"lint", "mysql", "FFFFFFFFF"},
		{"unit-test", "postgres", "FFFFFFFFF"},
		{"unit-test", "", "FFFFFFFFF"},
		{"unit-test", "mysql", "FFFFFFFFF"},
		{"", "postgres", "UUFUUFFFF"},
		{"", "", "UUFUUFFFF"},
		{"", "mysql", "FFFFFFFFF"},
	}
	counts := map[domain.Truth]int{}
	for _, c := range cases {
		fields["ci.job"], fields["db.engine"] = c.job, c.db
		for i, code := range []string{"flaky_db_lock", "", "network"} {
			for j, stack := range []string{"retry_transaction", "", "parse_config"} {
				fields["error.code"], fields["stack_tag"] = code, stack
				got := matcher.Match(paymentRule(), snapshot(fields)).Truth
				counts[got]++
				if "UFT"[got] != c.expected[3*i+j] {
					t.Errorf("job=%q db=%q error=%q stack=%q got %c, want %c", c.job, c.db, code, stack, "UFT"[got], c.expected[3*i+j])
				}
			}
		}
	}
	if counts[domain.True] != 1 || counts[domain.Unknown] != 15 || counts[domain.False] != 92 {
		t.Fatalf("unexpected matrix distribution: %v", counts)
	}
}

func TestPaymentBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name    string
		changes map[string]string
		want    domain.Truth
		action  domain.Action
		missing []string
	}{
		{"confirmed", nil, domain.True, domain.Apply, nil},
		{"missing current", map[string]string{"runtime.db_engine": ""}, domain.Unknown, domain.Caution, []string{"runtime.db_engine"}},
		{"missing historical", map[string]string{"db.engine": ""}, domain.Unknown, domain.Caution, []string{"db.engine"}},
		{"non-target job", map[string]string{"ci.job": "lint", "db.engine": "", "runtime.db_engine": ""}, domain.False, domain.Abstain, nil},
		{"adjacent service", map[string]string{"path": "service/cart/charge.go"}, domain.False, domain.Abstain, nil},
		{"unapproved stage", map[string]string{"stage": "maintenance"}, domain.False, domain.Abstain, nil},
		{"unsafe", map[string]string{"retry_safe": "false", "runtime.db_engine": ""}, domain.False, domain.Abstain, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var fields map[string]string
			load(t, "payment_valid.json", &fields)
			for key, value := range tc.changes {
				fields[key] = value
			}
			got := matcher.Match(paymentRule(), snapshot(fields))
			if got.Truth != tc.want || !slices.Equal(got.Missing, tc.missing) || policy.MaxAction(got.Truth, len(got.Missing) > 0) != tc.action {
				t.Fatalf("got %+v, want %v %v %v", got, tc.want, tc.missing, tc.action)
			}
		})
	}
}

func TestEmptyGroupsAndUnverifiedFacts(t *testing.T) {
	rule := domain.Rule{IncludeAll: []domain.Condition{{Field: "x", Op: "eq", Values: []string{"a"}}}}
	s := snapshot(map[string]string{"x": "a"})
	got := matcher.Match(rule, s)
	if got.Truth != domain.Unknown || policy.MaxAction(got.Truth, len(got.Missing) > 0) != domain.Abstain {
		t.Fatal("unconfirmed exclusions must stay silent")
	}
	rule.NoExclusionsConfirmed = true
	if matcher.Match(rule, s).Truth != domain.True {
		t.Fatal("empty alternative group is optional")
	}
	s.Fields["x"] = domain.ResolvedFact{Value: "a", UnknownReason: "conflict"}
	if matcher.Match(rule, s).Truth != domain.Unknown {
		t.Fatal("unverified value must stay unknown")
	}
}
