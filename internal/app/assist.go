package app

import (
	"context"
	"errors"
	"time"

	"github.com/pyz2190/sad/internal/gate"
	"github.com/pyz2190/sad/internal/store"
)

const (
	AssistReasonDisabled          = "disabled"
	AssistReasonNotAuthorized     = "not_authorized"
	AssistReasonNotPending        = "not_pending_review"
	AssistReasonModelFailed       = "model_failed"
	AssistReasonInvalidSuggestion = "invalid_suggestion"
	AssistReasonAssisted          = "assisted"
)

// AssistDeps contains the local store and optional model drafter. A nil
// Drafter is the default configuration and never calls a model.
type AssistDeps struct {
	Store   *store.Store
	Drafter gate.Drafter
	Now     func() time.Time
}

// AssistRequest explicitly opts one draft into optional model assistance.
type AssistRequest struct {
	DraftID   string
	Authorize bool
}

// AssistResult distinguishes a model call that failed from a path that never
// called a model. Applied is true only when the suggestion changed the draft.
type AssistResult struct {
	Draft       store.Draft
	ModelCalled bool
	Applied     bool
	Reason      string
}

// AssistDraft optionally asks a model to improve one pending draft. Without a
// configured drafter or explicit per-call authorization it makes no model
// call. Model failures and invalid suggestions leave the template untouched
// and editable; a successful suggestion still leaves status pending_review
// and only replaces hint/condition groups.
func AssistDraft(ctx context.Context, deps AssistDeps, request AssistRequest) (AssistResult, error) {
	if deps.Store == nil {
		return AssistResult{}, errors.New("assist: missing draft store")
	}
	draft, err := deps.Store.GetDraft(ctx, request.DraftID)
	if err != nil {
		return AssistResult{}, err
	}
	if draft.Status != store.DraftPendingReview {
		return AssistResult{Draft: draft, Reason: AssistReasonNotPending}, nil
	}
	if deps.Drafter == nil {
		return AssistResult{Draft: draft, Reason: AssistReasonDisabled}, nil
	}
	if !request.Authorize {
		return AssistResult{Draft: draft, Reason: AssistReasonNotAuthorized}, nil
	}

	input := gate.BuildModelInput(draft)
	suggestion, err := deps.Drafter.Suggest(ctx, input)
	if err != nil {
		return AssistResult{Draft: draft, ModelCalled: true, Reason: AssistReasonModelFailed}, nil
	}
	rule, err := gate.ApplySuggestion(draft.Rule, suggestion)
	if err != nil {
		return AssistResult{Draft: draft, ModelCalled: true, Reason: AssistReasonInvalidSuggestion}, nil
	}
	now := time.Now().UTC()
	if deps.Now != nil {
		now = deps.Now().UTC()
	}
	updated := draft
	updated.Rule = rule
	updated.UpdatedAt = now
	if err := deps.Store.PutDraft(ctx, updated); err != nil {
		return AssistResult{}, err
	}
	return AssistResult{
		Draft: updated, ModelCalled: true, Applied: true, Reason: AssistReasonAssisted,
	}, nil
}
