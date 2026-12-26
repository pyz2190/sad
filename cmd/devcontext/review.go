package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"

	"github.com/pyz2190/sad/internal/builder"
	"github.com/pyz2190/sad/internal/domain"
	"github.com/pyz2190/sad/internal/gate"
	"github.com/pyz2190/sad/internal/store"
)

func specFor(r domain.Rule) store.RuleSpec {
	convert := func(conditions []domain.Condition) []store.ConditionSpec {
		out := []store.ConditionSpec{}
		for _, c := range conditions {
			out = append(out, store.ConditionSpec{Field: c.Field, Op: c.Op, Values: c.Values})
		}
		return out
	}
	return store.RuleSpec{ID: r.ID, Owner: r.Owner, Project: r.Project, Kind: r.Kind, Risk: r.Risk, Revision: r.Revision, ExpiresAt: r.ExpiresAt, IncludeAll: convert(r.IncludeAll), IncludeAny: convert(r.IncludeAny), ExcludeAny: convert(r.ExcludeAny), NoExclusionsConfirmed: r.NoExclusionsConfirmed, Evidence: r.Evidence, WatchPaths: r.WatchPaths, Suite: r.Suite, Hint: r.Hint}
}

func draftCommand(ctx context.Context, home string, g *gate.DeliveryGate, args []string, in io.Reader, out io.Writer) error {
	if len(args) == 0 {
		return errors.New("draft list|active|show|diff|edit|approve|reject|export|revoke|log --repo <id>")
	}
	action := args[0]
	f := flag.NewFlagSet("draft", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	repo := f.String("repo", "", "repository")
	id := f.String("id", "", "draft id or active rule id")
	digest := f.String("digest", "", "reviewed rule digest")
	if err := f.Parse(args[1:]); err != nil {
		return err
	}
	ref, ok := g.Policy.Ref(*repo)
	if !ok || !inRepo(ref) || f.NArg() != 0 {
		return errors.New("invalid review scope")
	}
	write := json.NewEncoder(out).Encode
	db := g.State
	switch action {
	case "list":
		list, err := db.ListDrafts(ctx, *repo)
		if err != nil {
			return err
		}
		return write(list)
	case "active":
		list, err := db.ListRuleStates(ctx, *repo)
		if err != nil {
			return err
		}
		return write(list)
	case "log":
		list, err := db.Reviews(ctx, *repo)
		if err != nil {
			return err
		}
		return write(list)
	case "revoke":
		if err := db.RevokeActive(ctx, ref, *id, *digest); err != nil {
			return err
		}
		if err := notifyDeliveryChange(home); err != nil {
			return err
		}
		return write(map[string]string{"locally_revoked": *id, "digest": *digest, "base": ref.Commit})
	}
	d, err := db.GetDraft(ctx, *id)
	if err != nil || d.RepoID != *repo {
		return errors.New("unknown draft")
	}
	if action == "show" {
		return write(map[string]any{"id": d.ID, "digest": d.Rule.Digest, "status": d.Status, "base": ref.Commit, "rule": specFor(d.Rule)})
	}
	if action == "diff" {
		set, err := g.Rules.Load(ctx, ref)
		if err != nil {
			return err
		}
		var before *store.RuleSpec
		for _, rule := range set.Rules {
			if rule.ID == d.Rule.ID {
				spec := specFor(rule)
				before = &spec
				break
			}
		}
		return write(map[string]any{"base": ref.Commit, "before": before, "after": specFor(d.Rule), "digest": d.Rule.Digest})
	}
	if *digest == "" || d.Rule.Digest != *digest {
		return errors.New("review digest changed")
	}
	spec := specFor(d.Rule)
	if action == "edit" {
		raw, err := io.ReadAll(io.LimitReader(in, 65537))
		if err != nil || len(raw) > 65536 || strictRule(raw, &spec) != nil {
			return errors.New("invalid edited rule")
		}
	}
	var edit *domain.Rule
	if action != "reject" {
		if g.Clock.Now().Before(ref.SyncedAt) || g.Clock.Now().Sub(ref.SyncedAt) > gate.FreshnessWindow {
			return errors.New("sync before reviewing")
		}
		// Admission already established the minimum of two occurrences. Edits cannot change this metadata.
		r, bad := gate.Validate(gate.Proposal{Version: 1, Repo: d.RepoID, Project: d.Project, Failure: d.Failure, Operation: d.Operation, Summary: d.Summary, Occurrences: 2, Source: gate.Source{Kind: gate.SourceKind(d.SourceKind), Ref: d.SourceRef}, Rule: spec})
		if bad != nil || r.Project != *repo || len(r.Evidence) == 0 || !r.ExpiresAt.After(g.Clock.Now()) || r.ID != d.Rule.ID {
			return errors.New("invalid review input")
		}
		for _, group := range [][]domain.Condition{r.IncludeAll, r.IncludeAny, r.ExcludeAny} {
			for _, c := range group {
				if !builder.Known(c.Field) {
					return errors.New("unknown fact")
				}
			}
		}
		if err := g.Rules.VerifyEvidence(ctx, ref, r.Evidence); err != nil {
			return err
		}
		if action == "edit" {
			edit = &r
		} else if r.Digest != d.Rule.Digest {
			return errors.New("invalid draft digest")
		}
	}
	if err := db.ReviewDraft(ctx, d, action, ref.Commit, edit); err != nil {
		return err
	}
	if action == "export" {
		return write(spec)
	}
	updated, err := db.GetDraft(ctx, *id)
	if err != nil {
		return err
	}
	return write(map[string]any{"id": d.ID, "status": updated.Status, "digest": updated.Rule.Digest})
}
func strictRule(raw []byte, spec *store.RuleSpec) error {
	*spec = store.RuleSpec{}
	return strict(raw, spec)
}
