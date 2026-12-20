// Package gate implements Value Gate admission and delivery safety checks.
package gate

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/pyz2190/sad/internal/domain"
	"github.com/pyz2190/sad/internal/store"
)

// ProposalVersion is the proposal wire format version understood by Value Gate.
const ProposalVersion = 1

// SourceKind identifies where a contributor selected the proposal material.
type SourceKind string

const (
	SourceReview        SourceKind = "review"
	SourceFailureRecord SourceKind = "failure_record"
)

// Source is the hand-selected Review or failure record.
type Source struct {
	Kind SourceKind `json:"kind"`
	Ref  string     `json:"ref"`
}

// Proposal is one candidate correction submitted to Value Gate.
type Proposal struct {
	Version     int            `json:"v"`
	Repo        string         `json:"repo"`
	Source      Source         `json:"source"`
	Project     string         `json:"project"`
	Failure     string         `json:"failure"`
	Operation   string         `json:"operation"`
	Summary     string         `json:"summary"`
	Occurrences int            `json:"occurrences"`
	Rule        store.RuleSpec `json:"rule"`
}

// Outcome is the final disposition of a proposal.
type Outcome string

const (
	OutcomeDraft         Outcome = "draft"
	OutcomeNeedsEvidence Outcome = "needs_evidence"
	OutcomeDuplicate     Outcome = "duplicate"
	OutcomeArchived      Outcome = "archived"
	OutcomeRejected      Outcome = "rejected"
)

// Reason explains an outcome without echoing proposal text.
type Reason string

const (
	ReasonQualified         Reason = "qualified"
	ReasonMissingEvidence   Reason = "missing_evidence"
	ReasonEvidenceNotFound  Reason = "evidence_not_found"
	ReasonUnauthorizedRef   Reason = "unauthorized_reference"
	ReasonUnauthorizedRepo  Reason = "unauthorized_repo"
	ReasonDuplicate         Reason = "duplicate"
	ReasonOneOffNoise       Reason = "one_off_noise"
	ReasonUnknownField      Reason = "unknown_field"
	ReasonDuplicateKey      Reason = "duplicate_key"
	ReasonInvalidJSON       Reason = "invalid_json"
	ReasonInvalidProposal   Reason = "invalid_proposal"
	ReasonMissingField      Reason = "missing_field"
	ReasonIllegalOperator   Reason = "illegal_operator"
	ReasonExecutableContent Reason = "executable_content"
	ReasonInvalidRule       Reason = "invalid_rule"
)

// Decision is the structured Value Gate result.
type Decision struct {
	Outcome     Outcome  `json:"outcome"`
	Reason      Reason   `json:"reason"`
	Detail      string   `json:"detail,omitempty"`
	DraftID     string   `json:"draft_id,omitempty"`
	DuplicateOf string   `json:"duplicate_of,omitempty"`
	Missing     []string `json:"missing,omitempty"`
}

// DecodeError carries a structured rejection reason for malformed proposals.
type DecodeError struct {
	Reason Reason
	Detail string
}

func (e *DecodeError) Error() string {
	if e.Detail == "" {
		return "proposal decode error: " + string(e.Reason)
	}
	return "proposal decode error: " + string(e.Reason) + ": " + e.Detail
}

func reject(reason Reason, detail string) *Decision {
	return &Decision{Outcome: OutcomeRejected, Reason: reason, Detail: detail}
}

// Validate checks the closed proposal shape and returns the normalized rule.
// Evidence emptiness is handled later as needs_evidence, not as a malformed
// proposal. The returned decision is nil when the proposal is structurally valid.
func Validate(proposal Proposal) (domain.Rule, *Decision) {
	if proposal.Version != ProposalVersion {
		return domain.Rule{}, reject(ReasonInvalidProposal, "unsupported version")
	}
	for _, field := range []struct {
		name  string
		value string
	}{
		{"repo", proposal.Repo}, {"project", proposal.Project}, {"failure", proposal.Failure},
		{"operation", proposal.Operation}, {"summary", proposal.Summary},
		{"source.kind", string(proposal.Source.Kind)}, {"source.ref", proposal.Source.Ref},
	} {
		if strings.TrimSpace(field.value) == "" {
			return domain.Rule{}, &Decision{
				Outcome: OutcomeRejected, Reason: ReasonMissingField, Detail: field.name,
				Missing: []string{field.name},
			}
		}
	}
	switch proposal.Source.Kind {
	case SourceReview, SourceFailureRecord:
	default:
		return domain.Rule{}, reject(ReasonInvalidProposal, "source.kind")
	}
	if proposal.Occurrences < 1 {
		return domain.Rule{}, reject(ReasonInvalidProposal, "occurrences")
	}
	if field := executableField(proposal); field != "" {
		return domain.Rule{}, reject(ReasonExecutableContent, field)
	}
	if hasIllegalOperator(proposal.Rule) {
		return domain.Rule{}, reject(ReasonIllegalOperator, "rule condition")
	}

	spec := proposal.Rule
	if spec.Project == "" {
		spec.Project = proposal.Project
	}
	rule, err := store.BuildRule(spec)
	if err != nil {
		return domain.Rule{}, reject(ReasonInvalidRule, err.Error())
	}
	if rule.Project != proposal.Project {
		return domain.Rule{}, reject(ReasonInvalidProposal, "rule.project must match project")
	}
	if strings.TrimSpace(rule.Owner) == "" {
		return domain.Rule{}, &Decision{
			Outcome: OutcomeRejected, Reason: ReasonMissingField, Detail: "rule.owner",
			Missing: []string{"rule.owner"},
		}
	}
	if strings.TrimSpace(rule.Suite) == "" {
		return domain.Rule{}, &Decision{
			Outcome: OutcomeRejected, Reason: ReasonMissingField, Detail: "rule.suite",
			Missing: []string{"rule.suite"},
		}
	}
	return rule, nil
}

func hasIllegalOperator(spec store.RuleSpec) bool {
	for _, conditions := range [][]store.ConditionSpec{spec.IncludeAll, spec.IncludeAny, spec.ExcludeAny} {
		for _, condition := range conditions {
			switch condition.Op {
			case "eq", "neq", "prefix", "in":
			default:
				return true
			}
		}
	}
	return false
}

func executableField(proposal Proposal) string {
	fields := []struct {
		name  string
		value string
	}{
		{"source.ref", proposal.Source.Ref},
		{"project", proposal.Project},
		{"failure", proposal.Failure},
		{"operation", proposal.Operation},
		{"summary", proposal.Summary},
		{"rule.id", proposal.Rule.ID},
		{"rule.owner", proposal.Rule.Owner},
		{"rule.project", proposal.Rule.Project},
		{"rule.kind", proposal.Rule.Kind},
		{"rule.risk", proposal.Rule.Risk},
		{"rule.suite", proposal.Rule.Suite},
		{"rule.hint", proposal.Rule.Hint},
	}
	for _, path := range proposal.Rule.WatchPaths {
		fields = append(fields, struct {
			name  string
			value string
		}{"rule.watch_paths", path})
	}
	for _, evidence := range proposal.Rule.Evidence {
		fields = append(fields, struct {
			name  string
			value string
		}{"rule.evidence", evidence})
	}
	for _, group := range []struct {
		name       string
		conditions []store.ConditionSpec
	}{
		{"rule.include_all", proposal.Rule.IncludeAll},
		{"rule.include_any", proposal.Rule.IncludeAny},
		{"rule.exclude_any", proposal.Rule.ExcludeAny},
	} {
		for _, condition := range group.conditions {
			fields = append(fields, struct {
				name  string
				value string
			}{group.name + ".field", condition.Field})
			for _, value := range condition.Values {
				fields = append(fields, struct {
					name  string
					value string
				}{group.name + ".values", value})
			}
		}
	}
	for _, field := range fields {
		if hasExecutableContent(field.value) {
			return field.name
		}
	}
	return ""
}

var executableMarkers = []string{
	"<script", "</script", "<img", "<svg", "<iframe", "javascript:", "onerror=", "onload=",
	"$(", "`", "rm -rf", "curl ", "wget ", "powershell", "cmd.exe", "bash -c", "sh -c",
	"eval(", "os.system", "exec.command",
}

func hasExecutableContent(value string) bool {
	for _, r := range value {
		if (r < 0x20 && r != '\n' && r != '\r' && r != '\t') || r == 0x7f {
			return true
		}
	}
	lower := strings.ToLower(value)
	for _, marker := range executableMarkers {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func normalizeFingerprintPart(value string) string {
	return strings.ToLower(strings.Join(strings.Fields(strings.TrimSpace(value)), " "))
}

// Fingerprint is the dedupe key over project, failure, operation and handling
// summary. Whitespace and case are normalized before hashing.
func Fingerprint(project, failure, operation, summary string) string {
	parts := []string{
		normalizeFingerprintPart(project),
		normalizeFingerprintPart(failure),
		normalizeFingerprintPart(operation),
		normalizeFingerprintPart(summary),
	}
	raw, _ := json.Marshal(parts)
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// Summary returns a compact human-readable decision for diagnostics.
func (d Decision) Summary() string {
	text := fmt.Sprintf("%s/%s", d.Outcome, d.Reason)
	if d.Detail != "" {
		text += ": " + d.Detail
	}
	return text
}
