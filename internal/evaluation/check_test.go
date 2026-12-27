package evaluation_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/pyz2190/sad/internal/domain"
	"github.com/pyz2190/sad/internal/evaluation"
	"github.com/pyz2190/sad/internal/policy"
)

func put(t *testing.T, dir, name, text string) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0644); err != nil {
		t.Fatal(err)
	}
}
func fixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("../../" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestRevisionGate(t *testing.T) {
	const path = ".devcontext/rules.json"
	const extras = ".devcontext/cases/checkout.jsonl"
	root := t.TempDir()
	runGit(t, root, "init", "-b", "main")
	runGit(t, root, "config", "core.autocrlf", "false")
	commit := func() string {
		runGit(t, root, "add", "-A")
		runGit(t, root, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false", "commit", "--quiet", "-m", "fixture")
		return runGit(t, root, "rev-parse", "HEAD")
	}
	for _, p := range []string{extras, "testdata/payment/payment_valid.json", "testdata/payment/C48.jsonl"} {
		put(t, root, p, fixture(t, p))
	}
	raw := fixture(t, "testdata/checkout/fixture/.devcontext/rules.json")
	put(t, root, path, raw)
	put(t, root, "internal/evaluation/check.go", "trusted")
	put(t, root, "internal/builder/scene.go", "original")
	put(t, root, "internal/policy/old.go", "obsolete")
	base := commit()
	checker := evaluation.Checker{Root: root}
	check := func(t *testing.T, head string, invalid bool) evaluation.Result {
		t.Helper()
		r, err := checker.Compare(context.Background(), domain.Revision{RepoID: "owner/checkout", BaseCommit: base, HeadCommit: head}, domain.Suite{})
		if invalid != (err != nil) || invalid && r.L1 != domain.Invalid {
			t.Fatalf("unexpected status %s: %v", r.L1, err)
		}
		return r
	}
	candidate := func(name, data string) string {
		runGit(t, root, "reset", "--hard", base)
		put(t, root, name, data)
		return commit()
	}
	put(t, root, path, "worktree must be ignored")
	r := check(t, base, false)
	if !r.Passed() || r.ProtectedCases != 114 || r.AddedCases != 0 || len(r.Comparisons) != 114 {
		t.Fatalf("baseline: %s %d %+v", r.L1, r.ProtectedCases, r.Findings)
	}
	counts := map[string]int{}
	for _, item := range r.Comparisons[:108] {
		counts[item.After.Truth]++
	}
	if counts["true"] != 1 || counts["unknown"] != 15 || counts["false"] != 92 {
		t.Fatal(counts)
	}
	replace := func(a, b string) string { return candidate(path, strings.Replace(raw, a, b, 1)) }
	t.Run("cart counterexample", func(t *testing.T) {
		head := replace("service/payment/", "service/")
		r := check(t, head, false)
		if r.L1 != domain.Fail || r.Changes[0].Kind != "prefix_widened" || !slices.ContainsFunc(r.Findings, func(f domain.Finding) bool { return f.CaseID == "cart" && f.Actual == domain.Apply }) {
			t.Fatal(r.L1, r.Findings)
		}
	})
	t.Run("new enum and missing proof", func(t *testing.T) {
		head := replace(`"fix_ci", "debug"`, `"debug", "maintenance", "fix_ci"`)
		r := check(t, head, false)
		if r.L1 != domain.Inconclusive || r.Changes[0].Kind != "enum_added" || !slices.ContainsFunc(r.Comparisons, func(c evaluation.Comparison) bool {
			return c.Generated && c.Expected == "" && c.Given["stage"] == "maintenance" && c.Before.Truth == "false" && c.After.Action == domain.Apply
		}) {
			t.Fatal(r.L1, r.Findings)
		}
		checker.Approval = r.Binding
		if check(t, head, false).Passed() {
			t.Fatal("missing L2 allowed")
		}
		checker.L2Binding = r.Binding
		if !check(t, head, false).Passed() {
			t.Fatal("fresh review not applied")
		}
		head = replace("retry only the transaction", "retry every task")
		edited := check(t, head, false)
		diff := evaluation.HintDiff(edited.Changes, true)
		if edited.Binding == r.Binding || edited.L1 != domain.Inconclusive || edited.L2 != domain.NotRun || !strings.Contains(diff, "\x1b[31m- ") || !strings.Contains(diff, "\x1b[31m+ ") {
			t.Fatal("stale approval or missing redline")
		}
		checker.Approval = ""
		checker.L2Binding = ""
	})
	t.Run("predicate deletions", func(t *testing.T) {
		for _, tc := range []struct{ group, kind string }{{"include_all", "required_removed"}, {"exclude_any", "exclusion_removed"}} {
			var data struct {
				Rules []map[string]any `json:"rules"`
				V     int              `json:"v"`
			}
			if err := json.Unmarshal([]byte(raw), &data); err != nil {
				t.Fatal(err)
			}
			items := data.Rules[0][tc.group].([]any)
			data.Rules[0][tc.group] = items[:len(items)-1]
			b, _ := json.Marshal(data)
			r := check(t, candidate(path, string(b)), false)
			if r.L1 != domain.Fail || r.Changes[0].Kind != tc.kind {
				t.Fatal(r.L1, r.Changes)
			}
		}
	})
	t.Run("same set", func(t *testing.T) {
		if !check(t, replace(`"fix_ci", "debug"`, `"debug", "fix_ci"`), false).Passed() {
			t.Fatal("order changed semantics")
		}
	})
	t.Run("runtime maintenance keeps the baseline suite", func(t *testing.T) {
		runGit(t, root, "reset", "--hard", base)
		put(t, root, "internal/builder/scene.go", "updated")
		put(t, root, "internal/matcher/paths.go", "added")
		runGit(t, root, "rm", "internal/policy/old.go")
		put(t, root, "adapters/dsh/src/index.ts", "adapter")
		r := check(t, commit(), false)
		if !r.Passed() || r.ProtectedCases != 114 || len(r.Comparisons) != 114 || len(r.Changes) != 0 {
			t.Fatalf("unexpected maintenance comparison: %s, %d cases", r.L1, len(r.Comparisons))
		}
	})
	t.Run("no runtime edits alongside rule or case changes", func(t *testing.T) {
		for file, text := range map[string]string{
			path:                            strings.Replace(raw, "retry only the transaction", "retry the whole job", 1),
			".devcontext/cases/extra.jsonl": `{"case":"new-case","fixture":"payment_valid","given":{"stage":"fix_ci"},"expected_action":"apply"}`,
		} {
			runGit(t, root, "reset", "--hard", base)
			put(t, root, "internal/builder/scene.go", "updated")
			put(t, root, file, text)
			check(t, commit(), true)
		}
	})
	t.Run("tampering", func(t *testing.T) {
		check(t, candidate("internal/evaluation/check.go", "replace"), true)
		check(t, candidate(".github/workflows/other.yml", "workflow"), true)
		check(t, candidate("internal/policy/data.json", "{}"), true)
		check(t, candidate("contracts/v1/prepare.request.json", "{}"), true)
		runGit(t, root, "reset", "--hard", base)
		runGit(t, root, "rm", extras)
		check(t, commit(), true)
		check(t, replace(`"v": 1`, `"v":1, "v":1`), true)
		check(t, candidate(".devcontext/cases/new.jsonl", fixture(t, "testdata/payment/C48.jsonl")), true)
		check(t, "HEAD", true)
	})
	t.Run("append only", func(t *testing.T) {
		head := candidate(".devcontext/cases/new.jsonl", `{"case":"another","fixture":"payment_valid","given":{"stage":"fix_ci"},"expected_action":"abstain"}`)
		r := check(t, head, false)
		if r.AddedCases != 1 || r.L1 != domain.Fail {
			t.Fatal("candidate test ignored")
		}
	})
}

// Separate overlapping assertions, not a claim to have migrated legacy tests.
func TestReconstructedBoundaries(t *testing.T) {
	rules, err := evaluation.Rules([]byte(fixture(t, "testdata/checkout/fixture/.devcontext/rules.json")))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		k, v   string
		action domain.Action
	}{
		{"ci.job", "lint", domain.Abstain}, {"ci.job", "", domain.Caution}, {"ci.job", "unit-test", domain.Abstain},
		{"stage", "debug", domain.Apply}, {"stage", "maintenance", domain.Abstain}, {"stage", "", domain.Caution},
		{"db.engine", "mysql", domain.Abstain}, {"db.engine", "", domain.Caution},
		{"runtime.db_engine", "mysql", domain.Abstain}, {"runtime.db_engine", "", domain.Caution},
		{"path", "service/cart/charge.go", domain.Abstain}, {"path", "service/payment-old/x.go", domain.Abstain},
		{"error.code", "network", domain.Abstain}, {"stack_tag", "", domain.Caution},
		{"retry_safe", "false", domain.Abstain}, {"retry_safe", "", domain.Caution}, {"retry_safe", "true", domain.Apply},
	} {
		t.Run(tc.k+"="+tc.v, func(t *testing.T) {
			f := loadPaymentFields(t)
			f[tc.k] = tc.v
			s, err := evaluation.Snapshot(context.Background(), f)
			if err != nil {
				t.Fatal(err)
			}
			c := policy.Evaluate(rules[0], s, domain.Suggest)
			if c.Item.Action != tc.action {
				t.Fatalf("expected %s got %s", tc.action, c.Item.Action)
			}
		})
	}
}
