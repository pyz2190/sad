// Command context renders the four treatments from public inputs only.
// Hidden tests, expected decisions and model output never enter this process.
package main

import (
	"context"
	"encoding/json"
	"github.com/pyz2190/sad/internal/domain"
	"github.com/pyz2190/sad/internal/evaluation"
	"github.com/pyz2190/sad/internal/policy"
	"log"
	"os"
	"slices"
	"strings"
)

type message struct{ ID, Action, Text string }

func main() {
	var fields map[string]string
	if err := json.NewDecoder(os.Stdin).Decode(&fields); err != nil {
		log.Fatal(err)
	}
	ctx := context.Background()
	snapshot, err := evaluation.Snapshot(ctx, fields)
	if err != nil {
		log.Fatal(err)
	}
	raw, err := os.ReadFile("testdata/checkout/fixture/.devcontext/rules.json")
	if err != nil {
		log.Fatal(err)
	}
	rules, err := evaluation.Rules(raw)
	if err != nil {
		log.Fatal(err)
	}
	out := map[string][]message{"A": {}, "B": {}, "C": {}, "D": {}}
	recalled := policy.Expand(ctx, snapshot, rules, nil)
	// Rank the same lexical pool for C and D. Prefer exact error/stack words.
	score := func(r domain.Rule) int {
		n := 0
		for _, g := range [][]domain.Condition{r.IncludeAll, r.IncludeAny} {
			for _, c := range g {
				if (c.Field == "error.code" || c.Field == "stack_tag") && slices.Contains(c.Values, fields[c.Field]) {
					n++
				}
			}
		}
		return n
	}
	var pool []domain.Rule
	for _, r := range rules {
		out["B"] = append(out["B"], message{r.ID, "apply", r.Hint})
		if recalled[r.ID] {
			pool = append(pool, r)
		}
	}
	slices.SortFunc(pool, func(a, b domain.Rule) int {
		if diff := score(b) - score(a); diff != 0 {
			return diff
		}
		return strings.Compare(a.ID, b.ID)
	})
	var candidates []policy.Candidate
	remaining := policy.DefaultBudget
	for _, r := range pool {
		cost := len(r.ID) + len(r.Hint) + len(r.Evidence[0]) + len("matched") + 48
		if cost <= remaining && len(out["C"]) < 3 {
			out["C"] = append(out["C"], message{r.ID, "apply", r.Hint})
			remaining -= cost
		}
		candidates = append(candidates, policy.Evaluate(r, snapshot, domain.Suggest))
	}
	for _, c := range policy.Select(candidates, policy.DefaultBudget, nil) {
		out["D"] = append(out["D"], message{c.Rule.ID, string(c.Item.Action), c.Item.Text})
	}
	if err := json.NewEncoder(os.Stdout).Encode(out); err != nil {
		log.Fatal(err)
	}
}
