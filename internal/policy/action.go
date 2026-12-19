// Package policy constrains delivery of matched, eligible rules.
package policy

import "github.com/pyz2190/sad/internal/domain"

// MaxAction is an upper bound, before trust, mode, deduplication and budget.
// An unknown result without a safe, checkable gap cannot be shown.
func MaxAction(result domain.Truth, checkableGap bool) domain.Action {
	switch result {
	case domain.True:
		return domain.Apply
	case domain.Unknown:
		if checkableGap {
			return domain.Caution
		}
	}
	return domain.Abstain
}
