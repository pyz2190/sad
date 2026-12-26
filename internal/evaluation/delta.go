package evaluation

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/pyz2190/sad/internal/builder"
	"github.com/pyz2190/sad/internal/domain"
)

type Change struct {
	Rule, Group, Field, Kind string
	Before, After            []string
}
type probe struct {
	rule  string
	given map[string]string
}

// Compare predicates as sets. Never union two conjuncts on the same field.
func normalized(group []domain.Condition) map[string]domain.Condition {
	result := map[string]domain.Condition{}
	for _, c := range group {
		if c.Op == "eq" {
			c.Op = "in"
		}
		c.Values = slices.Clone(c.Values)
		slices.Sort(c.Values)
		c.Values = slices.Compact(c.Values)
		result[builder.Hash(c)] = c
	}
	return result
}

func unmatched(a, b map[string]domain.Condition) []domain.Condition {
	var keys []string
	for k := range a {
		if _, ok := b[k]; !ok {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	var out []domain.Condition
	for _, k := range keys {
		out = append(out, a[k])
	}
	return out
}

func conditionChanges(id, name string, old, next []domain.Condition) []Change {
	a, b := normalized(old), normalized(next)
	removed, added := unmatched(a, b), unmatched(b, a)
	var out []Change
	for _, c := range removed {
		kind := map[string]string{"include_all": "required_removed", "include_any": "alternative_removed", "exclude_any": "exclusion_removed"}[name]
		var after []string
		for i, n := range added {
			if c.Field != n.Field || c.Op != n.Op {
				continue
			}
			after = n.Values
			added = slices.Delete(added, i, i+1)
			kind = "values_changed"
			if c.Op == "prefix" && strings.HasPrefix(c.Values[0], after[0]) {
				kind = "prefix_widened"
			}
			if c.Op == "in" && slices.ContainsFunc(after, func(v string) bool { return !slices.Contains(c.Values, v) }) {
				kind = "enum_added"
			}
			break
		}
		out = append(out, Change{id, name, c.Field, kind, c.Values, after})
	}
	for _, n := range added {
		out = append(out, Change{id, name, n.Field, "condition_added", nil, n.Values})
	}
	return out
}

func changes(old, next []domain.Rule) ([]Change, []probe, bool, error) {
	var delta []Change
	var probes []probe
	needsL2 := false
	index := map[string]domain.Rule{}
	for _, r := range old {
		index[r.ID] = r
	}
	for _, r := range next {
		prior, ok := index[r.ID]
		delete(index, r.ID)
		if prior.Digest == r.Digest {
			continue
		}
		start := len(delta)
		if !ok {
			delta = append(delta, Change{Rule: r.ID, Kind: "rule_added"})
		}
		if prior.Hint != r.Hint {
			delta = append(delta, Change{r.ID, "body", "hint", "review_hint", strings.Split(prior.Hint, "\n"), strings.Split(r.Hint, "\n")})
		}
		for _, pair := range []struct {
			name string
			a, b []domain.Condition
		}{
			{"include_all", prior.IncludeAll, r.IncludeAll},
			{"include_any", prior.IncludeAny, r.IncludeAny},
			{"exclude_any", prior.ExcludeAny, r.ExcludeAny},
		} {
			delta = append(delta, conditionChanges(r.ID, pair.name, pair.a, pair.b)...)
		}
		// Revisions are tracked by the report binding, never as proof of approval.
		clean := func(v domain.Rule) string {
			v.Hint = ""
			v.Digest = ""
			v.Revision = 0
			v.IncludeAll = nil
			v.IncludeAny = nil
			v.ExcludeAny = nil
			return builder.Hash(v)
		}
		if ok && clean(prior) != clean(r) {
			delta = append(delta, Change{Rule: r.ID, Kind: "metadata_changed"})
		}
		if len(delta) > start && (r.Kind == "correction" || prior.Kind == "correction" || r.Kind == "fix") {
			needsL2 = true
		}
	}
	for _, r := range old {
		if _, ok := index[r.ID]; ok {
			delta = append(delta, Change{Rule: r.ID, Kind: "rule_removed"})
		}
	}
	// Only inputs are synthesized. An observed hit is never an oracle.
	seen := map[string]bool{}
	for _, d := range delta {
		if d.Group == "" || d.Group == "body" {
			continue
		}
		values := append(slices.Clone(d.After), d.Before...)
		values = append(values, "", "other")
		if d.Field == "path" {
			values = append(values, "service/cart/charge.go", "service/payment-old/test.go")
		}
		if d.Field == "retry_safe" {
			values = []string{"true", "false", ""}
		}
		for _, v := range values {
			if d.Field == "path" && strings.HasSuffix(v, "/") {
				v += "probe.go"
			}
			key := builder.Hash([]string{d.Rule, d.Field, v})
			if seen[key] {
				continue
			}
			seen[key] = true
			if len(probes) >= 512 {
				return nil, nil, false, fmt.Errorf("boundary input limit exceeded")
			}
			probes = append(probes, probe{d.Rule, map[string]string{d.Field: v}})
		}
	}
	return delta, probes, needsL2, nil
}

// Render only escaped user-controlled text. Never let a hint emit terminal controls.
func HintDiff(changes []Change, color bool) string {
	var b strings.Builder
	red, reset := "", ""
	if color {
		red, reset = "\x1b[31m", "\x1b[0m"
	}
	for _, d := range changes {
		if d.Kind != "review_hint" {
			continue
		}
		fmt.Fprintf(&b, "@@ %s hint @@\n", d.Rule)
		for i, lines := range [][]string{d.Before, d.After} {
			for _, line := range lines {
				fmt.Fprintf(&b, "%s%c %s%s\n", red, "-+"[i], strconv.Quote(line), reset)
			}
		}
	}
	return b.String()
}
