// Package matcher evaluates previously compiled rules against a frozen snapshot.
// The caller is responsible for authorization, scope and delivery policy.
package matcher

import (
	"slices"
	"strings"

	"github.com/pyz2190/sad/internal/domain"
)

type Result struct {
	Truth   domain.Truth
	Missing []string
}

// Decide evaluates A AND B AND NOT X. A known failure wins over missing facts.
func Decide(all, anyOf, excluded domain.Truth) domain.Truth {
	switch {
	case all == domain.False || anyOf == domain.False || excluded == domain.True:
		return domain.False
	case all == domain.True && anyOf == domain.True && excluded == domain.False:
		return domain.True
	default:
		return domain.Unknown
	}
}

func Match(rule domain.Rule, snapshot domain.Snapshot) Result {
	var missing []string
	group := func(conditions []domain.Condition, decisive, fallback domain.Truth) domain.Truth {
		start := len(missing)
		result := fallback
		for _, c := range conditions {
			fact := snapshot.Fields[c.Field]
			v := evaluate(c, fact)
			if v == decisive {
				// Other missing fields in a decided group cannot affect it.
				missing = missing[:start]
				return v
			}
			if v == domain.Unknown {
				result = domain.Unknown
				if !fact.Verified {
					missing = append(missing, c.Field)
				}
			}
		}
		return result
	}
	a := group(rule.IncludeAll, domain.False, domain.True)
	b := domain.True
	if len(rule.IncludeAny) > 0 {
		b = group(rule.IncludeAny, domain.True, domain.False)
	}
	x := domain.Unknown
	if len(rule.ExcludeAny) > 0 || rule.NoExclusionsConfirmed {
		x = group(rule.ExcludeAny, domain.True, domain.False)
	}
	result := Result{Truth: Decide(a, b, x)}
	if result.Truth == domain.Unknown {
		slices.Sort(missing)
		result.Missing = slices.Compact(missing)
	}
	return result
}

func evaluate(c domain.Condition, f domain.ResolvedFact) domain.Truth {
	if !f.Verified || f.Value == "" || len(c.Values) == 0 || (c.Op != "in" && len(c.Values) != 1) {
		return domain.Unknown
	}
	values := []string{f.Value}
	if strings.Contains(f.Value, "\n") {
		values = strings.Split(f.Value, "\n")
	}
	var ok bool
	switch c.Op {
	case "eq":
		ok = slices.Contains(values, c.Values[0])
	case "neq":
		ok = !slices.Contains(values, c.Values[0])
	case "prefix":
		if c.Values[0] == "" {
			return domain.Unknown
		}
		ok = slices.ContainsFunc(values, func(v string) bool { return strings.HasPrefix(v, c.Values[0]) })
	case "in":
		ok = slices.ContainsFunc(values, func(v string) bool { return slices.Contains(c.Values, v) })
	default:
		return domain.Unknown
	}
	if ok {
		return domain.True
	}
	return domain.False
}
