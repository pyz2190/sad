package feedback

import (
	"github.com/pyz2190/sad/internal/domain"
	"github.com/pyz2190/sad/internal/store"
)

// AdoptionStatus is intentionally limited to unknown or confirmed adopted.
// No receipt is not evidence of non-adoption.
type AdoptionStatus string

const (
	AdoptionUnknown AdoptionStatus = "unknown"
	AdoptionAdopted AdoptionStatus = "adopted"
)

// Summary separates real and replay feedback counts. Conflicted keys are
// excluded from both maps and reported only through Conflicts.
type Summary struct {
	Real      map[domain.EventKind]int
	Replay    map[domain.EventKind]int
	Conflicts int
}

// Summarize counts events by kind. Replay events never enter Real.
func Summarize(events []store.EventRecord, conflicts []store.EventConflictRecord) Summary {
	summary := Summary{
		Real:      make(map[domain.EventKind]int),
		Replay:    make(map[domain.EventKind]int),
		Conflicts: len(conflicts),
	}
	for _, event := range events {
		if event.Conflict {
			continue
		}
		target := summary.Real
		if event.Replay {
			target = summary.Replay
		}
		target[event.Event.Kind]++
	}
	return summary
}

// AdoptionStatusFor returns adopted only for a confirmed real adopted receipt.
// Missing receipts, replay-only receipts and conflicted keys remain unknown.
func AdoptionStatusFor(events []store.EventRecord, decisionID string) AdoptionStatus {
	for _, event := range events {
		if event.Replay || event.Conflict {
			continue
		}
		if event.Event.DecisionID == decisionID && event.Event.Kind == domain.Adopted {
			return AdoptionAdopted
		}
	}
	return AdoptionUnknown
}
