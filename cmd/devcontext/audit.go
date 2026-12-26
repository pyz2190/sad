package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"strings"

	"github.com/pyz2190/sad/internal/domain"
	"github.com/pyz2190/sad/internal/feedback"
	"github.com/pyz2190/sad/internal/gate"
	"github.com/pyz2190/sad/internal/store"
)

// The host cannot manufacture reviewer outcomes via the v1 feedback endpoint.
func auditCommand(ctx context.Context, g *gate.DeliveryGate, args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New("audit summary|trace|record|queue --repo <id>")
	}
	f := flag.NewFlagSet("audit", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	repo := f.String("repo", "", "trusted repository")
	id := f.String("decision", "", "delivery")
	verdict := f.String("verdict", "", "positive, negative or adopted")
	evidence := f.String("evidence", "", "reviewed evidence in the trusted commit")
	if err := f.Parse(args[1:]); err != nil {
		return err
	}
	ref, ok := g.Policy.Ref(*repo)
	if !ok || !inRepo(ref) || f.NArg() != 0 {
		return errors.New("invalid audit scope")
	}
	db := g.State
	write := json.NewEncoder(out).Encode
	if args[0] == "record" {
		if *evidence == "" || !allowDecision(ctx, g, *id) {
			return errors.New("review requires a current decision and evidence")
		}
		sent, err := db.GetEvent(ctx, *repo, "engine", "sent-"+*id)
		if err != nil || sent.Event.Kind != domain.Delivered || sent.Event.DecisionID != *id {
			return errors.New("delivery required")
		}
		if err := g.Rules.VerifyEvidence(ctx, ref, []string{*evidence}); err != nil {
			return err
		}
		kind := domain.OutcomeObserved
		switch *verdict {
		case "negative", "positive":
		case "adopted":
			kind = domain.Adopted
		default:
			return errors.New("invalid outcome")
		}
		eventKey := "outcome-" + *id
		if kind == domain.Adopted {
			eventKey = "manual-adoption-" + *id
		}
		now := g.Clock.Now()
		event := domain.Event{Version: 1, Repo: *repo, Source: "reviewer", EventID: eventKey, Kind: kind, DecisionID: *id, OccurredAt: now, EvidenceRef: *verdict + ":" + *evidence}
		if prev, err := db.GetEvent(ctx, *repo, "reviewer", eventKey); err == nil {
			event.OccurredAt = prev.Event.OccurredAt
		} else if !errors.Is(err, store.ErrNotFound) {
			return err
		}
		result, err := db.IngestFeedbackEvent(ctx, event, now, false)
		if err != nil {
			return err
		}
		if result == store.EventConflict {
			return errors.New("conflicting outcome isolated")
		}
		return write(map[string]any{"result": result, "decision": *id})
	}
	events, err := db.ListEvents(ctx, *repo)
	if err != nil {
		return err
	}
	switch args[0] {
	case "summary":
		conflicts, err := db.ListEventConflicts(ctx, *repo)
		if err != nil {
			return err
		}
		return write(feedback.Summarize(events, conflicts))
	case "trace":
		trace, err := db.Trace(ctx, *repo, *id)
		if err != nil {
			return err
		}
		scoped := []store.EventRecord{}
		for _, e := range events {
			if e.Event.DecisionID == *id {
				scoped = append(scoped, e)
			}
		}
		return write(map[string]any{"trace": trace, "events": scoped, "adoption": feedback.AdoptionStatusFor(scoped, *id)})
	case "queue":
		type review struct {
			Rule, Digest      string
			Revision          uint64
			Negative          []string
			Repeated, Revoked bool
		}
		queue := map[string]*review{}
		for _, row := range events {
			e := row.Event
			if row.Replay || row.Conflict || e.Source != "reviewer" || e.Kind != domain.OutcomeObserved || !strings.HasPrefix(e.EvidenceRef, "negative:") {
				continue
			}
			d, err := db.GetDecision(ctx, e.DecisionID)
			if err != nil {
				return err
			}
			item := queue[d.Decision.RuleDigest]
			if item == nil {
				revoked, err := db.Revoked(ctx, *repo, d.Decision)
				if err != nil {
					return err
				}
				item = &review{Rule: d.Decision.RuleID, Digest: d.Decision.RuleDigest, Revision: d.Decision.Revision, Revoked: revoked}
				queue[item.Digest] = item
			}
			item.Negative = append(item.Negative, e.DecisionID)
			item.Repeated = len(item.Negative) > 1
		}
		return write(queue)
	default:
		return errors.New("unknown audit operation")
	}
}
