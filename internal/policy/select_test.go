package policy

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/pyz2190/sad/internal/domain"
)

type mock bool

func (m mock) Candidates(context.Context, domain.Snapshot, []domain.Rule) ([]string, error) {
	if !m {
		return nil, errors.New("offline")
	}
	return []string{"a", "a", "secret"}, nil
}
func TestPolicy(t *testing.T) {
	if Restrict(domain.Suggest, domain.Observe) != domain.Observe || Restrict(domain.Off, domain.Suggest) != domain.Off {
		t.Fatal("mode escalation")
	}
	var cs []Candidate
	for i := 4; i > 0; i-- {
		id := fmt.Sprint(i)
		r := domain.Rule{ID: id, Digest: id, Revision: 1, Hint: "check " + id, Evidence: []string{"review"}, NoExclusionsConfirmed: true}
		cs = append(cs, Evaluate(r, domain.Snapshot{}, domain.Suggest))
	}
	out := Select(cs, 800, nil)
	if len(out) != 3 || out[0].Rule.ID != "1" || len(Select(cs, 5, nil)) != 0 {
		t.Fatal("sort/budget")
	}
	if Select(cs, 800, map[string]bool{out[0].Fingerprint: true})[0].Rule.ID != "2" {
		t.Fatal("duplicate")
	}
	cs[0].Rule.Suite = "pay"
	cs[1].Rule.Suite = "pay"
	cs[0].Item.Text = "opposite"
	if out := Select(cs, 800, nil); len(out) != 3 || out[2].Item.Action != domain.Caution || out[2].Item.Reason != "rule_conflict" {
		t.Fatal("conflict")
	}
	if len(Select([]Candidate{cs[3], cs[3]}, 800, nil)) != 1 {
		t.Fatal("duplicate in batch")
	}
}
func TestSemanticOnlyAddsAuthorizedCandidates(t *testing.T) {
	s := domain.Snapshot{Fields: map[string]domain.ResolvedFact{"runtime.db_engine": {Verified: true, Value: "mysql"}}}
	a := domain.Rule{ID: "a", Hint: "check", Evidence: []string{"e"}, ExcludeAny: []domain.Condition{{Field: "runtime.db_engine", Op: "neq", Values: []string{"postgres"}}}}
	rules := []domain.Rule{a}
	for _, m := range []domain.SemanticRecall{nil, mock(false)} {
		if len(Expand(context.Background(), s, rules, m)) != 0 {
			t.Fatal("unexpected recall")
		}
	}
	ids := Expand(context.Background(), s, rules, mock(true))
	if len(ids) != 1 || !ids["a"] || Evaluate(a, s, domain.Suggest).Decision.Action != domain.Abstain {
		t.Fatal("semantic bypass")
	}
	delete(s.Fields, "runtime.db_engine")
	if Evaluate(a, s, domain.Suggest).Decision.Action != domain.Caution {
		t.Fatal("semantic override of missing fact")
	}
	s.Fields["error.code"] = domain.ResolvedFact{Verified: true, Value: "flaky_db_lock"}
	a.Hint = "check flaky_db_lock"
	if !Expand(context.Background(), s, []domain.Rule{a}, mock(false))["a"] {
		t.Fatal("lexical fallback")
	}
}
