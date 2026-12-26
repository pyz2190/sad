package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/pyz2190/sad/internal/domain"
	"github.com/pyz2190/sad/internal/gate"
	"github.com/pyz2190/sad/internal/store"
)

var historyID = regexp.MustCompile("^[a-f0-9]{32}$")

func parseHistory(value string) ([]string, error) {
	ids := strings.Split(value, ",")
	if len(ids) > 32 {
		return nil, errors.New("history limit exceeded")
	}
	seen := map[string]bool{}
	for _, id := range ids {
		if !historyID.MatchString(id) || seen[id] {
			return nil, errors.New("invalid history id")
		}
		seen[id] = true
	}
	return ids, nil
}

// The optional DSH control stream is independent of the v1 stdout envelope.
// Only attest evidence for prior deliveries owned by this exact host task.
func historyReceipt(ctx context.Context, g *gate.DeliveryGate, req domain.PrepareRequest, ids []string, evaluated map[string]domain.Decision, response domain.PrepareResponse, w io.Writer) error {
	state, err := g.State.GetRepoState(ctx, req.Repo)
	if err != nil {
		return err
	}
	invalid := []string{}
	for _, id := range ids {
		sent, err := g.State.GetEvent(ctx, req.Repo, "engine", "sent-"+id)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		if sent.Event.Kind != domain.Delivered || sent.Event.DecisionID != id {
			continue
		}
		d, err := g.State.GetDecision(ctx, id)
		if err != nil {
			return err
		}
		run, err := g.State.GetRun(ctx, d.RunID)
		if err != nil {
			return err
		}
		s := run.Scope
		if s.RepoID != req.Repo || s.TaskID != string(req.Host)+"/"+req.Task || s.AttemptID != strconv.FormatUint(req.Attempt, 10) || s.OperationID != req.Operation || s.TestID != req.Test {
			continue
		}
		revoked, err := g.State.Revoked(ctx, req.Repo, d.Decision)
		if err != nil {
			return err
		}
		previous, err := g.State.GetEvent(ctx, req.Repo, "engine", "invalid-"+id)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		confirmed := err == nil && previous.Event.DecisionID == id && previous.Event.Kind == domain.Invalidated && previous.Event.EvidenceRef == "confirmed"
		expired := !state.SyncedAt.IsZero() && g.Clock.Now().Sub(state.SyncedAt) > gate.FreshnessWindow
		current, matched := evaluated[d.Decision.RuleDigest]
		disproved := matched && current.RuleID == d.Decision.RuleID && current.Result == domain.False
		// A caution about missing facts is superseded only by an actual apply.
		upgraded := false
		if matched && d.Decision.Action == domain.Caution {
			for _, item := range response.Items {
				if item.DecisionID == current.ID && item.Action == domain.Apply {
					upgraded = true
				}
			}
		}
		if confirmed || state.Paused || revoked || expired || disproved || upgraded {
			if !confirmed {
				now := g.Clock.Now()
				if _, err := g.State.InsertEvent(ctx, domain.Event{Version: 1, Repo: req.Repo, Source: "engine", EventID: "invalid-" + id, Kind: domain.Invalidated, DecisionID: id, OccurredAt: now, EvidenceRef: "confirmed"}, now); err != nil {
					return err
				}
			}
			invalid = append(invalid, id)
		}
	}
	return json.NewEncoder(w).Encode(map[string]any{"request": req.Request, "epoch": req.Epoch, "invalidated": invalid})
}

// A change signal only. Neither presence nor contents authorize delivery.
func notifyDeliveryChange(home string) error {
	f, err := os.CreateTemp(home, ".delivery-*")
	if err != nil {
		return err
	}
	name := f.Name()
	defer os.Remove(name)
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(name, filepath.Join(home, "delivery.version"))
}
