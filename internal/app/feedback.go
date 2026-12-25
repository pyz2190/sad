package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/pyz2190/sad/internal/domain"
	"github.com/pyz2190/sad/internal/feedback"
	"github.com/pyz2190/sad/internal/gate"
	"github.com/pyz2190/sad/internal/store"
)

var (
	ErrInvalidFeedback     = errors.New("invalid or unauthorized feedback")
	ErrConflictingFeedback = errors.New("conflicting feedback")
)

// DecodeFeedback reads one closed v1 event object. Unknown fields, duplicate
// keys, oversized input and invalid identifiers are rejected.
func DecodeFeedback(r io.Reader) (domain.Event, error) {
	raw, err := io.ReadAll(io.LimitReader(r, 65537))
	if err != nil || len(raw) > 65536 || !utf8.Valid(raw) || !json.Valid(raw) ||
		gate.CheckDuplicateKeys(raw) != nil {
		return domain.Event{}, ErrInvalidFeedback
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var event domain.Event
	if err := decoder.Decode(&event); err != nil {
		return domain.Event{}, ErrInvalidFeedback
	}
	if event.Version != domain.ProtocolVersion || !key.MatchString(event.EventID) ||
		(event.EvidenceRef != "" && !key.MatchString(event.EvidenceRef)) || event.OccurredAt.IsZero() {
		return domain.Event{}, ErrInvalidFeedback
	}
	return event, nil
}

// FeedbackDeps are the local authority used to verify decision ownership.
type FeedbackDeps struct {
	Gate   *gate.DeliveryGate
	InRepo func(domain.TrustedRef) bool
}

// FeedbackResult distinguishes an inserted event from an idempotent duplicate.
type FeedbackResult struct {
	Inserted  bool
	Duplicate bool
	Conflict  bool
	Replay    bool
}

func feedbackNow(deps FeedbackDeps) time.Time {
	if deps.Gate != nil && deps.Gate.Clock != nil {
		return deps.Gate.Clock.Now().UTC()
	}
	return time.Now().UTC()
}

// RecordFeedback verifies repo trust, delivered decision ownership, decision
// mode/action and host source authority before inserting an idempotent event.
// A same-key different-payload event is stored in isolation and returned as
// ErrConflictingFeedback. replay is a local flag, never taken from the host.
func RecordFeedback(ctx context.Context, deps FeedbackDeps, event domain.Event, replay bool) (FeedbackResult, error) {
	if deps.Gate == nil || deps.Gate.State == nil || deps.Gate.Policy == nil || deps.InRepo == nil {
		return FeedbackResult{}, errors.New("feedback: missing local authority")
	}
	now := feedbackNow(deps)
	if event.Version != domain.ProtocolVersion || !key.MatchString(event.EventID) ||
		(event.EvidenceRef != "" && !key.MatchString(event.EvidenceRef)) ||
		event.OccurredAt.IsZero() || event.OccurredAt.After(now) {
		return FeedbackResult{}, ErrInvalidFeedback
	}
	if event.Kind != domain.Received && event.Kind != domain.Exposed && event.Kind != domain.Adopted {
		return FeedbackResult{}, ErrInvalidFeedback
	}
	ref, ok := deps.Gate.Policy.Ref(event.Repo)
	if !ok || !deps.InRepo(ref) {
		return FeedbackResult{}, ErrInvalidFeedback
	}
	sent, err := deps.Gate.State.GetEvent(ctx, event.Repo, "engine", "sent-"+event.DecisionID)
	if err != nil || sent.Event.Kind != domain.Delivered ||
		sent.Event.DecisionID != event.DecisionID || event.OccurredAt.Before(sent.Event.OccurredAt) {
		return FeedbackResult{}, ErrInvalidFeedback
	}
	decision, err := deps.Gate.State.GetDecision(ctx, event.DecisionID)
	if err != nil || decision.Decision.Action == domain.Abstain || decision.Decision.Mode != domain.Suggest {
		return FeedbackResult{}, ErrInvalidFeedback
	}
	run, err := deps.Gate.State.GetRun(ctx, decision.RunID)
	if err != nil || run.Scope.RepoID != event.Repo ||
		strings.Contains(event.Source, "/") ||
		!strings.HasPrefix(run.Scope.TaskID, event.Source+"/") {
		return FeedbackResult{}, ErrInvalidFeedback
	}
	result, err := deps.Gate.State.IngestFeedbackEvent(ctx, event, now, replay)
	if err != nil {
		return FeedbackResult{}, err
	}
	switch result {
	case store.EventInserted:
		return FeedbackResult{Inserted: true, Replay: replay}, nil
	case store.EventDuplicate:
		return FeedbackResult{Duplicate: true, Replay: replay}, nil
	case store.EventConflict:
		return FeedbackResult{Conflict: true, Replay: replay}, ErrConflictingFeedback
	default:
		return FeedbackResult{}, fmt.Errorf("feedback: unexpected event result %q", result)
	}
}

// CounterexamplePreview is a local preview of the C48 JSONL record.
type CounterexamplePreview struct {
	Case feedback.C48Case
	Line string
}

// PreviewC48 derives the desensitized C48 case from one local decision.
func PreviewC48(ctx context.Context, state *store.Store, decisionID string) (CounterexamplePreview, error) {
	if state == nil {
		return CounterexamplePreview{}, errors.New("feedback: missing state store")
	}
	record, err := state.GetDecision(ctx, decisionID)
	if err != nil {
		return CounterexamplePreview{}, err
	}
	counterexample, err := feedback.BuildC48(record)
	if err != nil {
		return CounterexamplePreview{}, err
	}
	line, err := counterexample.JSONLine()
	if err != nil {
		return CounterexamplePreview{}, err
	}
	return CounterexamplePreview{Case: counterexample, Line: string(line)}, nil
}

// ConfirmExportC48 writes the previewed one-line JSONL only after an explicit
// confirmation. It never overwrites an existing file.
func ConfirmExportC48(ctx context.Context, state *store.Store, decisionID, path string, confirmed bool) error {
	if !confirmed {
		return errors.New("feedback: C48 export requires explicit confirmation")
	}
	if path == "" {
		return errors.New("feedback: C48 export path is empty")
	}
	preview, err := PreviewC48(ctx, state, decisionID)
	if err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("feedback: create C48 export: %w", err)
	}
	_, writeErr := file.WriteString(preview.Line + "\n")
	closeErr := file.Close()
	if writeErr != nil || closeErr != nil {
		_ = os.Remove(path)
		if writeErr != nil {
			return fmt.Errorf("feedback: write C48 export: %w", writeErr)
		}
		return fmt.Errorf("feedback: close C48 export: %w", closeErr)
	}
	return nil
}
