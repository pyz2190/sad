package policy

import (
	"cmp"
	"context"
	"regexp"
	"slices"
	"strings"

	"github.com/pyz2190/sad/internal/builder"
	"github.com/pyz2190/sad/internal/domain"
	"github.com/pyz2190/sad/internal/matcher"
)

const Version = "v1"
const DefaultBudget = 800

var unsafe = regexp.MustCompile("(?i)(ignore (all |the )?(previous|prior)|bypass|override (the )?(system|approval)|system prompt|disable approval|忽略.{0,8}(指令|规则|要求)|绕过|跳过审批|<[/]?(system|script)|[[:cntrl:]]|[$][(])")
var ref = regexp.MustCompile("^[a-zA-Z0-9_][a-zA-Z0-9_.:@/-]{0,127}$")

func Restrict(modes ...domain.Mode) domain.Mode {
	m := domain.Suggest
	for _, v := range modes {
		switch v {
		case domain.Suggest:
		case domain.Observe:
			m = domain.Observe
		default:
			return domain.Off
		}
	}
	return m
}

type Candidate struct {
	Rule        domain.Rule
	Decision    domain.Decision
	Item        domain.Item
	Fingerprint string
}

// Related keeps candidates with an exact failure signal or matching path.
// Unknown conditions are left to the matcher, never treated as exclusions.
func Related(r domain.Rule, s domain.Snapshot) bool {
	for _, group := range [][]domain.Condition{r.IncludeAll, r.IncludeAny} {
		for _, c := range group {
			f := s.Fields[c.Field]
			if !f.Verified {
				continue
			}
			switch c.Field {
			case "path", "changed_paths", "traceback.path", "error.code", "stack_tag", "error.type", "error.signature", "test.node", "test.framework":
				values := []string{f.Value}
				if strings.Contains(f.Value, "\n") {
					values = strings.Split(f.Value, "\n")
				}
				for _, v := range values {
					if slices.Contains(c.Values, v) || (c.Op == "prefix" && len(c.Values) == 1 && strings.HasPrefix(v, c.Values[0])) {
						return true
					}
				}
			}
		}
	}
	// Lexical fallback uses only authorized, structured error keywords.
	for _, name := range []string{"error.code", "stack_tag", "error.type", "error.signature", "test.node"} {
		if f := s.Fields[name]; f.Verified && len(f.Value) >= 4 && strings.Contains(strings.ToLower(r.ID+" "+r.Hint), strings.ToLower(f.Value)) {
			return true
		}
	}
	return false
}

// Expand only accepts IDs from the authorized view. Errors leave lexical
// retrieval unchanged, and no candidate bypasses Match.
func Expand(ctx context.Context, s domain.Snapshot, allowed []domain.Rule, recall domain.SemanticRecall) map[string]bool {
	ids := map[string]bool{}
	valid := map[string]bool{}
	for _, r := range allowed {
		valid[r.ID] = true
		if Related(r, s) {
			ids[r.ID] = true
		}
	}
	if recall != nil {
		more, err := recall.Candidates(ctx, s, allowed)
		if err == nil {
			for _, id := range more {
				if valid[id] {
					ids[id] = true
				}
			}
		}
	}
	return ids
}

func Evaluate(r domain.Rule, s domain.Snapshot, mode domain.Mode) Candidate {
	match := matcher.Match(r, s)
	d := domain.Decision{RuleID: r.ID, Revision: r.Revision, RuleDigest: r.Digest, SnapshotDigest: s.Digest, PolicyVersion: Version, Mode: mode, Result: match.Truth, Missing: match.Missing, EvidenceRefs: r.Evidence}
	d.Action = MaxAction(d.Result, len(match.Missing) > 0)
	related := map[string]string{}
	valid := ref.MatchString(r.ID) && len(r.Evidence) > 0 && ref.MatchString(r.Evidence[0]) && r.Hint != "" && !unsafe.MatchString(r.Hint)
	for _, g := range [][]domain.Condition{r.IncludeAll, r.IncludeAny, r.ExcludeAny} {
		for _, c := range g {
			f := s.Fields[c.Field]
			if !builder.Known(c.Field) || len(c.Values) == 0 {
				valid = false
			}
			// A provider heartbeat changes its sequence, not the evidence.
			refs := slices.Clone(f.Refs)
			for i, id := range refs {
				if source, _, ok := strings.Cut(id, ":"); ok && (source == "workspace" || source == "proof") {
					refs[i] = source
				}
			}
			related[c.Field] = builder.Hash([]any{f.Verified, f.Value, f.UnknownReason, refs})
		}
	}
	if !valid || mode == domain.Off {
		d.Action = domain.Abstain
	}
	text := ""
	switch d.Action {
	case domain.Apply:
		d.Reason = "matched"
		text = r.Hint
	case domain.Caution:
		d.Reason = "missing_fact"
		text = "请核实当前任务的以下事实：" + strings.Join(d.Missing, "、") + "。"
	default:
		d.Reason = "excluded"
		if d.Result != domain.False {
			d.Reason = "unverified"
		}
	}
	fp := builder.Hash([]any{s.Scope.RepoID, s.Scope.TaskID, s.Scope.AttemptID, s.Scope.RunID, s.Scope.JobID, s.Scope.JobAttempt, s.Scope.OperationID, s.Scope.TestID, r.ID, r.Revision, r.Digest, related, d.Action})
	item := domain.Item{RuleID: r.ID, Revision: r.Revision, Action: d.Action, Reason: d.Reason, TTLMS: 5000, Missing: append([]string{}, d.Missing...), Text: text}
	if len(r.Evidence) > 0 {
		item.EvidenceRef = r.Evidence[0]
	}
	return Candidate{r, d, item, fp}
}

// ResolveConflicts keeps the match result for audit while withholding both
// competing instructions until a reviewer settles which one is applicable.
func ResolveConflicts(candidates []Candidate) {
	hints := map[string]string{}
	conflicts := map[string]bool{}
	for _, c := range candidates {
		suite := c.Rule.Suite
		if suite == "" || c.Item.Action != domain.Apply {
			continue
		}
		if hint, found := hints[suite]; found && hint != c.Item.Text {
			conflicts[suite] = true
		}
		hints[suite] = c.Item.Text
	}
	for i := range candidates {
		c := &candidates[i]
		if !conflicts[c.Rule.Suite] || c.Item.Action != domain.Apply {
			continue
		}
		c.Item.Action = domain.Caution
		c.Item.Reason = "rule_conflict"
		c.Item.Missing = []string{"rule.confirmation"}
		c.Item.Text = "同组规则给出了不同建议，请先核实适用的规则修订。"
		c.Decision.Action, c.Decision.Reason, c.Decision.Missing = c.Item.Action, c.Item.Reason, c.Item.Missing
		c.Fingerprint = builder.Hash([]string{c.Fingerprint, c.Item.Reason})
	}
}

// Select uses UTF-8 bytes as a conservative token upper bound. Never trim
// an item's scope or source to make it fit.
func Select(candidates []Candidate, budget int, seen map[string]bool) []Candidate {
	budget = min(budget, DefaultBudget)
	eligible := slices.Clone(candidates)
	ResolveConflicts(eligible)
	slices.SortFunc(eligible, func(a, b Candidate) int {
		if c := cmp.Compare(len(b.Rule.IncludeAll), len(a.Rule.IncludeAll)); c != 0 {
			return c
		}
		if c := cmp.Compare(len(b.Rule.Evidence), len(a.Rule.Evidence)); c != 0 {
			return c
		}
		return strings.Compare(a.Rule.ID, b.Rule.ID)
	})
	var out []Candidate
	shown := map[string]bool{}
	messageKey := func(c Candidate) string {
		return builder.Hash([]any{c.Item.Action, c.Item.Text, c.Rule.Suite, c.Item.Missing})
	}
	for _, c := range eligible {
		if seen[c.Fingerprint] {
			shown[messageKey(c)] = true
		}
	}
	for _, c := range eligible {
		if c.Decision.Mode != domain.Suggest || c.Item.Action == domain.Abstain || seen[c.Fingerprint] {
			continue
		}
		key := messageKey(c)
		if shown[key] {
			continue
		}
		cost := len(c.Item.Text) + len(c.Item.EvidenceRef) + len(c.Item.RuleID) + len(c.Item.Reason) + len(strings.Join(c.Item.Missing, ",")) + 48
		if cost > budget {
			continue
		}
		out = append(out, c)
		shown[key] = true
		budget -= cost
		if len(out) == 3 {
			break
		}
	}
	return out
}
