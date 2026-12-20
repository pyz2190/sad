package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/pyz2190/sad/internal/gate"
	"github.com/pyz2190/sad/internal/store"
)

const maxProposalBytes = 64 << 10

// DecodeProposal reads one closed JSON v1 proposal. It rejects unknown
// fields, duplicate keys (at any depth), trailing data and oversized input.
func DecodeProposal(r io.Reader) (gate.Proposal, error) {
	raw, err := io.ReadAll(io.LimitReader(r, maxProposalBytes+1))
	if err != nil {
		return gate.Proposal{}, &gate.DecodeError{Reason: gate.ReasonInvalidJSON, Detail: "read failed"}
	}
	if len(raw) > maxProposalBytes || !utf8.Valid(raw) || !json.Valid(raw) {
		return gate.Proposal{}, &gate.DecodeError{Reason: gate.ReasonInvalidJSON, Detail: "invalid or oversized JSON"}
	}
	if err := gate.CheckDuplicateKeys(raw); err != nil {
		return gate.Proposal{}, err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var proposal gate.Proposal
	if err := decoder.Decode(&proposal); err != nil {
		reason := gate.ReasonInvalidJSON
		if strings.Contains(err.Error(), "unknown field") {
			reason = gate.ReasonUnknownField
		}
		return gate.Proposal{}, &gate.DecodeError{Reason: reason, Detail: err.Error()}
	}
	return proposal, nil
}

// ProposeDeps are the local trusted inputs used by the propose use case.
type ProposeDeps struct {
	Policy *store.TrustPolicy
	Rules  *store.GitRuleStore
	Store  *store.Store
	Now    func() time.Time
}

// ProposeResult contains the gate decision and, when qualified, the draft.
type ProposeResult struct {
	Decision gate.Decision
	Draft    *store.Draft
}

// Propose applies Value Gate to one proposal. It verifies local repo trust
// and evidence in the pinned commit before dedupe and reuse-value decisions.
// A qualified proposal is stored only in the separate draft table; it is
// never added to rule_index or returned by GitRuleStore.Load.
func Propose(ctx context.Context, deps ProposeDeps, proposal gate.Proposal) (ProposeResult, error) {
	if deps.Policy == nil || deps.Rules == nil || deps.Store == nil {
		return ProposeResult{}, errors.New("propose: missing policy, rule store or state store")
	}
	now := time.Now().UTC()
	if deps.Now != nil {
		now = deps.Now().UTC()
	}

	rule, rejection := gate.Validate(proposal)
	if rejection != nil {
		return ProposeResult{Decision: *rejection}, nil
	}
	fingerprint := gate.Fingerprint(proposal.Project, proposal.Failure, proposal.Operation, proposal.Summary)
	record := store.ProposalGateRecord{
		RepoID: proposal.Repo, Fingerprint: fingerprint, CreatedAt: now,
	}
	finish := func(decision gate.Decision, draft *store.Draft) (ProposeResult, error) {
		record.Outcome = string(decision.Outcome)
		record.Reason = string(decision.Reason)
		record.DraftID = decision.DraftID
		record.DuplicateOf = decision.DuplicateOf
		if err := deps.Store.RecordProposal(ctx, record, draft); err != nil {
			return ProposeResult{}, err
		}
		return ProposeResult{Decision: decision, Draft: draft}, nil
	}

	ref, ok := deps.Policy.Ref(proposal.Repo)
	if !ok {
		return finish(gate.Decision{Outcome: gate.OutcomeRejected, Reason: gate.ReasonUnauthorizedRepo}, nil)
	}
	// Verify local trust and the pinned branch before any evidence check.
	if len(rule.Evidence) == 0 {
		if err := deps.Rules.VerifyEvidence(ctx, ref, nil); err != nil {
			return classifyEvidenceError(err, finish)
		}
		return finish(gate.Decision{
			Outcome: gate.OutcomeNeedsEvidence, Reason: gate.ReasonMissingEvidence,
			Missing: []string{"evidence"},
		}, nil)
	}
	if err := deps.Rules.VerifyEvidence(ctx, ref, rule.Evidence); err != nil {
		return classifyEvidenceError(err, finish)
	}

	existing, found, err := deps.Store.FindDraftByFingerprint(ctx, proposal.Repo, fingerprint)
	if err != nil {
		return ProposeResult{}, err
	}
	if found {
		return finish(gate.Decision{
			Outcome: gate.OutcomeDuplicate, Reason: gate.ReasonDuplicate,
			DuplicateOf: existing.Rule.ID, DraftID: existing.ID,
		}, nil)
	}
	if proposal.Occurrences < 2 {
		return finish(gate.Decision{Outcome: gate.OutcomeArchived, Reason: gate.ReasonOneOffNoise}, nil)
	}

	draftID := newDraftID(proposal, fingerprint, now)
	draft := &store.Draft{
		ID:          draftID,
		RepoID:      proposal.Repo,
		Fingerprint: fingerprint,
		Project:     proposal.Project,
		Failure:     proposal.Failure,
		Operation:   proposal.Operation,
		Summary:     proposal.Summary,
		Rule:        rule,
		SourceKind:  string(proposal.Source.Kind),
		SourceRef:   proposal.Source.Ref,
		Status:      store.DraftPendingReview,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	return finish(gate.Decision{
		Outcome: gate.OutcomeDraft, Reason: gate.ReasonQualified, DraftID: draftID,
	}, draft)
}

func classifyEvidenceError(err error, finish func(gate.Decision, *store.Draft) (ProposeResult, error)) (ProposeResult, error) {
	switch {
	case errors.Is(err, store.ErrEvidenceMissing):
		return finish(gate.Decision{
			Outcome: gate.OutcomeNeedsEvidence, Reason: gate.ReasonEvidenceNotFound,
			Missing: []string{"evidence"},
		}, nil)
	case errors.Is(err, store.ErrUnsafePath):
		return finish(gate.Decision{
			Outcome: gate.OutcomeRejected, Reason: gate.ReasonUnauthorizedRef,
		}, nil)
	case errors.Is(err, store.ErrUntrusted):
		return finish(gate.Decision{
			Outcome: gate.OutcomeRejected, Reason: gate.ReasonUnauthorizedRepo,
		}, nil)
	default:
		return ProposeResult{}, err
	}
}

func newDraftID(proposal gate.Proposal, fingerprint string, now time.Time) string {
	raw := strings.Join([]string{
		proposal.Repo, fingerprint, string(proposal.Source.Kind), proposal.Source.Ref,
		now.Format(time.RFC3339Nano),
	}, "\x00")
	sum := sha256.Sum256([]byte(raw))
	return "draft-" + hex.EncodeToString(sum[:8])
}
