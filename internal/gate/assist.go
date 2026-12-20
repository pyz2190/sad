package gate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/pyz2190/sad/internal/domain"
	"github.com/pyz2190/sad/internal/store"
)

// ModelInput is the closed, redacted payload allowed to leave the process for
// optional model-assisted drafting. Owner, source ref, evidence, watch paths,
// repository id and fingerprint are intentionally not part of it.
type ModelInput struct {
	Project               string                `json:"project"`
	Failure               string                `json:"failure"`
	Operation             string                `json:"operation"`
	Summary               string                `json:"summary"`
	RuleID                string                `json:"rule_id"`
	Kind                  string                `json:"kind"`
	Risk                  string                `json:"risk"`
	Suite                 string                `json:"suite"`
	Hint                  string                `json:"hint"`
	IncludeAll            []store.ConditionSpec `json:"include_all"`
	IncludeAny            []store.ConditionSpec `json:"include_any"`
	ExcludeAny            []store.ConditionSpec `json:"exclude_any"`
	NoExclusionsConfirmed bool                  `json:"no_exclusions_confirmed"`
}

// ModelSuggestion is the only editable rule material a model may propose.
// It has no fields for authorization, verification, status, owner or evidence.
type ModelSuggestion struct {
	Hint       string                `json:"hint"`
	IncludeAll []store.ConditionSpec `json:"include_all"`
	IncludeAny []store.ConditionSpec `json:"include_any"`
	ExcludeAny []store.ConditionSpec `json:"exclude_any"`
}

// Drafter is the optional model boundary. Implementations must only receive
// the already-redacted ModelInput.
type Drafter interface {
	Suggest(ctx context.Context, input ModelInput) (ModelSuggestion, error)
}

// DecodeSuggestion strictly decodes a model response. Unknown fields such as
// authorized, verified or status are rejected, as are duplicate keys.
func DecodeSuggestion(data []byte) (ModelSuggestion, error) {
	if !json.Valid(data) {
		return ModelSuggestion{}, errors.New("gate: invalid model suggestion JSON")
	}
	if err := CheckDuplicateKeys(data); err != nil {
		return ModelSuggestion{}, err
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var suggestion ModelSuggestion
	if err := decoder.Decode(&suggestion); err != nil {
		return ModelSuggestion{}, fmt.Errorf("gate: decode model suggestion: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return ModelSuggestion{}, errors.New("gate: model suggestion has trailing data")
	}
	return suggestion, nil
}

var (
	emailRE     = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)
	urlRE       = regexp.MustCompile(`(?i)\b(?:https?|ftp)://[^\s]+`)
	ipv4RE      = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}\b`)
	userPathRE  = regexp.MustCompile(`(?i)(?:[A-Za-z]:\\Users\\[^\\\s]+|/Users/[^/\s]+|/home/[^/\s]+)`)
	secretKVRE  = regexp.MustCompile(`(?i)\b(password|passwd|pwd|secret|token|api[_-]?key|authorization)\s*[:=]\s*(?:bearer\s+)?(?:"[^"]*"|'[^']*'|[^\s,;]+)`)
	bearerRE    = regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9._~+/\-=]+`)
	longTokenRE = regexp.MustCompile(`\b[A-Za-z0-9_\-]{24,}\b`)
)

// RedactText removes common identity, log-secret and path patterns and
// collapses whitespace before optional model input leaves the process.
func RedactText(value string) string {
	value = emailRE.ReplaceAllString(value, "[email]")
	value = urlRE.ReplaceAllString(value, "[url]")
	value = ipv4RE.ReplaceAllString(value, "[ip]")
	value = userPathRE.ReplaceAllString(value, "[userpath]")
	value = bearerRE.ReplaceAllString(value, "Bearer [secret]")
	value = secretKVRE.ReplaceAllString(value, "$1=[secret]")
	value = longTokenRE.ReplaceAllString(value, "[token]")
	value = strings.Join(strings.Fields(value), " ")
	return truncateRunes(value, 512)
}

func truncateRunes(value string, limit int) string {
	if utf8.RuneCountInString(value) <= limit {
		return value
	}
	runes := []rune(value)
	return string(runes[:limit]) + "…"
}

func redactConditions(in []domain.Condition) []store.ConditionSpec {
	if in == nil {
		return nil
	}
	out := make([]store.ConditionSpec, 0, len(in))
	for _, condition := range in {
		values := make([]string, 0, len(condition.Values))
		for _, value := range condition.Values {
			values = append(values, RedactText(value))
		}
		out = append(out, store.ConditionSpec{
			Field: RedactText(condition.Field), Op: condition.Op, Values: values,
		})
	}
	return out
}

// BuildModelInput is the only conversion from a local draft to model input.
// It copies an explicit whitelist of fields and redacts every free-text value.
func BuildModelInput(draft store.Draft) ModelInput {
	return ModelInput{
		Project:               RedactText(draft.Project),
		Failure:               RedactText(draft.Failure),
		Operation:             RedactText(draft.Operation),
		Summary:               RedactText(draft.Summary),
		RuleID:                draft.Rule.ID,
		Kind:                  RedactText(draft.Rule.Kind),
		Risk:                  RedactText(draft.Rule.Risk),
		Suite:                 RedactText(draft.Rule.Suite),
		Hint:                  RedactText(draft.Rule.Hint),
		IncludeAll:            redactConditions(draft.Rule.IncludeAll),
		IncludeAny:            redactConditions(draft.Rule.IncludeAny),
		ExcludeAny:            redactConditions(draft.Rule.ExcludeAny),
		NoExclusionsConfirmed: draft.Rule.NoExclusionsConfirmed,
	}
}

// ApplySuggestion validates a model suggestion and returns a new rule that
// keeps all non-editable template fields (owner, evidence, suite, watch paths,
// revision, expiry, exclusions confirmation). Only hint and condition groups
// may change.
func ApplySuggestion(base domain.Rule, suggestion ModelSuggestion) (domain.Rule, error) {
	spec := store.RuleSpec{
		ID: base.ID, Owner: base.Owner, Project: base.Project, Kind: base.Kind, Risk: base.Risk,
		Revision: base.Revision, ExpiresAt: base.ExpiresAt,
		IncludeAll: suggestion.IncludeAll, IncludeAny: suggestion.IncludeAny, ExcludeAny: suggestion.ExcludeAny,
		NoExclusionsConfirmed: base.NoExclusionsConfirmed,
		Evidence:              base.Evidence, WatchPaths: base.WatchPaths, Suite: base.Suite,
		Hint: suggestion.Hint,
	}
	if hasIllegalOperator(spec) {
		return domain.Rule{}, errors.New("gate: model suggestion has an illegal operator")
	}
	if hasExecutableContent(suggestion.Hint) {
		return domain.Rule{}, errors.New("gate: model suggestion contains executable content")
	}
	for _, group := range [][]store.ConditionSpec{suggestion.IncludeAll, suggestion.IncludeAny, suggestion.ExcludeAny} {
		for _, condition := range group {
			if hasExecutableContent(condition.Field) {
				return domain.Rule{}, errors.New("gate: model suggestion contains executable content")
			}
			for _, value := range condition.Values {
				if hasExecutableContent(value) {
					return domain.Rule{}, errors.New("gate: model suggestion contains executable content")
				}
			}
		}
	}
	rule, err := store.BuildRule(spec)
	if err != nil {
		return domain.Rule{}, fmt.Errorf("gate: invalid model suggestion: %w", err)
	}
	return rule, nil
}
