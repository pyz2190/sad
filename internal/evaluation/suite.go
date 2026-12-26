// Package evaluation compares immutable revisions without reading the live
// workspace, personal decision history, model state or trust configuration.
package evaluation

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"time"
	"unicode/utf8"

	"github.com/pyz2190/sad/internal/builder"
	"github.com/pyz2190/sad/internal/domain"
	"github.com/pyz2190/sad/internal/gate"
	"github.com/pyz2190/sad/internal/policy"
	"github.com/pyz2190/sad/internal/store"
)

const Target = "payment.retry"

func decode(data []byte, dst any) error {
	if !utf8.Valid(data) || bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		return fmt.Errorf("invalid JSON")
	}
	if err := gate.CheckDuplicateKeys(data); err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	return dec.Decode(dst)
}

func Rules(raw []byte) ([]domain.Rule, error) {
	var m struct {
		V     int
		Rules []store.RuleSpec
	}
	if err := decode(raw, &m); err != nil {
		return nil, err
	}
	if m.V != 1 || len(m.Rules) == 0 || len(m.Rules) > 256 {
		return nil, fmt.Errorf("invalid v1 manifest")
	}
	ids := map[string]bool{}
	rules := make([]domain.Rule, 0, len(m.Rules))
	for _, spec := range m.Rules {
		r, err := store.BuildRule(spec)
		if err != nil {
			return nil, err
		}
		if ids[r.ID] || r.Project != "checkout" || len(r.Evidence) == 0 || len(r.Hint) > 4096 {
			return nil, fmt.Errorf("invalid or duplicate checkout rule %q", r.ID)
		}
		for _, group := range [][]domain.Condition{r.IncludeAll, r.IncludeAny, r.ExcludeAny} {
			for _, c := range group {
				if !builder.Known(c.Field) || len(c.Values) > 128 {
					return nil, fmt.Errorf("invalid condition on %q", c.Field)
				}
				for _, v := range c.Values {
					if v == "" || len(v) > 256 {
						return nil, fmt.Errorf("invalid value on %q", c.Field)
					}
				}
			}
		}
		ids[r.ID] = true
		rules = append(rules, r)
	}
	return rules, nil
}

// Reconstructed from the independent truth table in matcher_test.go.
// These are not the unavailable legacy archive's vectors.
func matrix() []domain.Case {
	var cases []domain.Case
	actions := map[rune]domain.Action{'T': domain.Apply, 'U': domain.Caution, 'F': domain.Abstain}
	rows := []string{"TUFUUFFFF", "UUFUUFFFF", "FFFFFFFFF",
		"FFFFFFFFF", "FFFFFFFFF", "FFFFFFFFF",
		"FFFFFFFFF", "FFFFFFFFF", "FFFFFFFFF",
		"UUFUUFFFF", "UUFUUFFFF", "FFFFFFFFF"}
	for n, row := range rows {
		for j, want := range row {
			cases = append(cases, domain.Case{ID: fmt.Sprintf("matrix-%03d", len(cases)+1), Fixture: "payment_valid", ExpectedAction: actions[want], Given: map[string]string{
				"ci.job":     []string{"integration-test", "lint", "unit-test", ""}[n/3],
				"db.engine":  []string{"postgres", "", "mysql"}[n%3],
				"error.code": []string{"flaky_db_lock", "", "network"}[j/3],
				"stack_tag":  []string{"retry_transaction", "", "parse_config"}[j%3],
			}})
		}
	}
	return cases
}

// Snapshot materializes a synthetic, scoped observation through the production
// collector. Empty fields stay absent. No data is written to the host store.
func Snapshot(ctx context.Context, values map[string]string) (domain.Snapshot, error) {
	for key := range values {
		if !builder.Known(key) {
			return domain.Snapshot{}, fmt.Errorf("unknown field %q", key)
		}
	}
	repo := values["project"]
	if repo == "" {
		repo = "checkout"
	}
	s := domain.Scope{RepoID: repo, TaskID: "review", AttemptID: "1", BaseRevision: "base", WorkingRevision: "work", FailureRevision: "bad", RunID: "run", JobID: "job", JobAttempt: "1", OperationID: "charge", TestID: "lock", Epoch: 1}
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	o := builder.Local{Repo: repo, Job: values["ci.job"], FailureRef: "fixture", Historical: values["db.engine"], Current: values["runtime.db_engine"], Path: values["path"], Stage: values["stage"], Code: values["error.code"], Stack: values["stack_tag"], Sequence: 1, ObservedAt: at, Proof: "fixed-proof"}
	if v := values["retry_safe"]; v != "" {
		if v != "true" && v != "false" {
			return domain.Snapshot{}, fmt.Errorf("invalid safety flag")
		}
		safe := v == "true"
		o.Safe = &safe
	}
	facts, err := o.Collect(ctx, s)
	if err != nil {
		return domain.Snapshot{}, err
	}
	return builder.Build(s, at, facts, o.Proof), nil
}

type Outcome struct {
	Truth  string
	Action domain.Action
	Shown  []string
	Text   string
}

func outcome(ctx context.Context, rules []domain.Rule, s domain.Snapshot, id string) Outcome {
	result := Outcome{Action: domain.Abstain, Truth: "absent"}
	ids := policy.Expand(ctx, s, rules, nil)
	var candidates []policy.Candidate
	for _, r := range rules {
		if r.Project != s.Scope.RepoID || (!r.ExpiresAt.IsZero() && !r.ExpiresAt.After(s.AsOf)) {
			continue
		}
		if !ids[r.ID] && r.ID != id {
			continue
		}
		c := policy.Evaluate(r, s, domain.Suggest)
		if r.ID == id {
			result.Truth = []string{"unknown", "false", "true"}[c.Decision.Result]
		}
		if ids[r.ID] {
			candidates = append(candidates, c)
		}
	}
	for _, c := range policy.Select(candidates, policy.DefaultBudget, nil) {
		result.Shown = append(result.Shown, c.Rule.ID)
		result.Text += c.Item.Text + "\n"
		if c.Rule.ID == id {
			result.Action = c.Item.Action
		}
	}
	return result
}

func input(ctx context.Context, fixture, changes map[string]string) (domain.Snapshot, error) {
	fields := maps.Clone(fixture)
	maps.Copy(fields, changes)
	return Snapshot(ctx, fields)
}
