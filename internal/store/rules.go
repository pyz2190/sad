package store

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	pathpkg "path"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/pyz2190/sad/internal/domain"
)

const (
	// RulesManifestPath is the repository-relative path of the trusted rules.
	RulesManifestPath = ".devcontext/rules.json"
	// RuleManifestVersion is the only rule manifest version understood here.
	RuleManifestVersion = 1
	// RuleParserVersion identifies the parsing and digest rules used to build
	// rule_index. Bump it whenever those rules change.
	RuleParserVersion = "devcontext-rules-v1"
)

var ruleKeyPattern = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.:@/-]{0,127}$`)

type ruleManifest struct {
	Version int            `json:"v"`
	Rules   []ruleDocument `json:"rules"`
}

type ruleDocument struct {
	ID                    string              `json:"id"`
	Owner                 string              `json:"owner"`
	Project               string              `json:"project"`
	Kind                  string              `json:"kind"`
	Risk                  string              `json:"risk"`
	Revision              uint64              `json:"revision"`
	ExpiresAt             time.Time           `json:"expires_at"`
	IncludeAll            []conditionDocument `json:"include_all"`
	IncludeAny            []conditionDocument `json:"include_any"`
	ExcludeAny            []conditionDocument `json:"exclude_any"`
	NoExclusionsConfirmed bool                `json:"no_exclusions_confirmed"`
	Evidence              []string            `json:"evidence"`
	WatchPaths            []string            `json:"watch_paths"`
	Suite                 string              `json:"suite"`
	Hint                  string              `json:"hint"`
}

type conditionDocument struct {
	Field  string   `json:"field"`
	Op     string   `json:"op"`
	Values []string `json:"values"`
}

// RuleSpec is the JSON shape of one rule in a trusted manifest or proposal.
type RuleSpec = ruleDocument

// ConditionSpec is the JSON shape of one rule condition.
type ConditionSpec = conditionDocument

// DomainRule converts the spec without validation or digest computation.
func (doc RuleSpec) DomainRule() domain.Rule { return doc.rule() }

// BuildRule normalizes, validates and computes the digest for one rule spec.
func BuildRule(spec RuleSpec) (domain.Rule, error) {
	rule := normalizeRule(spec.rule())
	if err := validateRule(rule); err != nil {
		return domain.Rule{}, err
	}
	digest, err := digestRule(rule)
	if err != nil {
		return domain.Rule{}, err
	}
	rule.Digest = digest
	return rule, nil
}

func (doc ruleDocument) rule() domain.Rule {
	conditions := func(in []conditionDocument) []domain.Condition {
		if in == nil {
			return nil
		}
		out := make([]domain.Condition, 0, len(in))
		for _, condition := range in {
			out = append(out, domain.Condition{
				Field: condition.Field, Op: condition.Op, Values: condition.Values,
			})
		}
		return out
	}
	return domain.Rule{
		ID: doc.ID, Owner: doc.Owner, Project: doc.Project, Kind: doc.Kind, Risk: doc.Risk,
		Revision: doc.Revision, ExpiresAt: doc.ExpiresAt,
		IncludeAll: conditions(doc.IncludeAll), IncludeAny: conditions(doc.IncludeAny),
		ExcludeAny: conditions(doc.ExcludeAny), NoExclusionsConfirmed: doc.NoExclusionsConfirmed,
		Evidence: doc.Evidence, WatchPaths: doc.WatchPaths, Suite: doc.Suite, Hint: doc.Hint,
	}
}

// decodeRuleManifest decodes a trusted rules manifest and returns rules with
// computed digests, sorted by id.
func decodeRuleManifest(raw []byte) ([]domain.Rule, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var manifest ruleManifest
	if err := decoder.Decode(&manifest); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrRuleFormat, err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%w: trailing data", ErrRuleFormat)
	}
	if manifest.Version != RuleManifestVersion {
		return nil, fmt.Errorf("%w: unsupported rule manifest version %d", ErrRuleFormat, manifest.Version)
	}

	rules := make([]domain.Rule, 0, len(manifest.Rules))
	seen := make(map[string]bool, len(manifest.Rules))
	for i, doc := range manifest.Rules {
		rule, err := BuildRule(doc)
		if err != nil {
			return nil, fmt.Errorf("%w: rule %d: %w", ErrRuleFormat, i, err)
		}
		if seen[rule.ID] {
			return nil, fmt.Errorf("%w: duplicate rule id %q", ErrRuleFormat, rule.ID)
		}
		seen[rule.ID] = true
		rules = append(rules, rule)
	}
	sort.Slice(rules, func(i, j int) bool { return rules[i].ID < rules[j].ID })
	return rules, nil
}

func normalizeRule(rule domain.Rule) domain.Rule {
	normalizeConditions := func(in []domain.Condition) []domain.Condition {
		if in == nil {
			return []domain.Condition{}
		}
		for i := range in {
			if in[i].Values == nil {
				in[i].Values = []string{}
			}
		}
		return in
	}
	rule.IncludeAll = normalizeConditions(rule.IncludeAll)
	rule.IncludeAny = normalizeConditions(rule.IncludeAny)
	rule.ExcludeAny = normalizeConditions(rule.ExcludeAny)
	if rule.Evidence == nil {
		rule.Evidence = []string{}
	}
	if rule.WatchPaths == nil {
		rule.WatchPaths = []string{}
	}
	if !rule.ExpiresAt.IsZero() {
		rule.ExpiresAt = rule.ExpiresAt.UTC()
	}
	return rule
}

func validateRule(rule domain.Rule) error {
	if !ruleKeyPattern.MatchString(rule.ID) {
		return fmt.Errorf("invalid rule id %q", rule.ID)
	}
	if rule.Revision == 0 {
		return fmt.Errorf("rule %q has revision 0", rule.ID)
	}
	if strings.TrimSpace(rule.Hint) == "" {
		return fmt.Errorf("rule %q has an empty hint", rule.ID)
	}
	for _, group := range []struct {
		name       string
		conditions []domain.Condition
	}{
		{"include_all", rule.IncludeAll},
		{"include_any", rule.IncludeAny},
		{"exclude_any", rule.ExcludeAny},
	} {
		for _, condition := range group.conditions {
			if !ruleKeyPattern.MatchString(condition.Field) {
				return fmt.Errorf("rule %q %s has invalid field %q", rule.ID, group.name, condition.Field)
			}
			switch condition.Op {
			case "eq", "neq", "prefix", "in":
			default:
				return fmt.Errorf("rule %q %s has invalid operator %q", rule.ID, group.name, condition.Op)
			}
			if len(condition.Values) == 0 {
				return fmt.Errorf("rule %q %s field %q has no values", rule.ID, group.name, condition.Field)
			}
			if condition.Op != "in" && len(condition.Values) != 1 {
				return fmt.Errorf("rule %q %s field %q operator %q needs one value", rule.ID, group.name, condition.Field, condition.Op)
			}
		}
	}
	for _, watchPath := range rule.WatchPaths {
		if err := validateRepoPath(watchPath); err != nil {
			return fmt.Errorf("%w: rule %q watch_path %q: %v", ErrUnsafePath, rule.ID, watchPath, err)
		}
	}
	return nil
}

func validateRepoPath(path string) error {
	if path == "" || path == "." {
		return errors.New("empty path")
	}
	if !fs.ValidPath(path) || pathpkg.Clean(path) != path {
		return errors.New("path is not clean and repository-relative")
	}
	if strings.ContainsRune(path, '\\') {
		return errors.New("backslash is not allowed")
	}
	for _, r := range path {
		if r < 0x20 || r == 0x7f {
			return errors.New("control character is not allowed")
		}
	}
	if len(path) >= 2 && path[1] == ':' &&
		((path[0] >= 'a' && path[0] <= 'z') || (path[0] >= 'A' && path[0] <= 'Z')) {
		return errors.New("drive-letter path is not allowed")
	}
	return nil
}

func digestRule(rule domain.Rule) (string, error) {
	rule = normalizeRule(rule)
	rule.Digest = ""
	raw, err := json.Marshal(rule)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

func digestRuleSet(rules []domain.Rule) string {
	sorted := append([]domain.Rule(nil), rules...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].ID < sorted[j].ID })
	hash := sha256.New()
	for _, rule := range sorted {
		_, _ = io.WriteString(hash, rule.ID)
		_, _ = hash.Write([]byte{0})
		_, _ = io.WriteString(hash, rule.Digest)
		_, _ = hash.Write([]byte{'\n'})
	}
	return "sha256:" + hex.EncodeToString(hash.Sum(nil))
}
