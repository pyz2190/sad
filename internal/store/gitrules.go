package store

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"

	"github.com/pyz2190/sad/internal/domain"
)

// GitRuleStore loads rules from a pinned commit and validates every path
// against the trusted Git tree. It implements domain.RuleStore.
type GitRuleStore struct {
	policy  *TrustPolicy
	cache   *Store
	gitPath string
}

// GitRuleStoreOption configures a GitRuleStore.
type GitRuleStoreOption func(*GitRuleStore)

// WithRuleCache enables the SQLite rule_index cache on the store.
func WithRuleCache(cache *Store) GitRuleStoreOption {
	return func(s *GitRuleStore) { s.cache = cache }
}

// WithGitExecutable overrides the git executable used by the store.
func WithGitExecutable(path string) GitRuleStoreOption {
	return func(s *GitRuleStore) { s.gitPath = path }
}

// NewGitRuleStore creates a trusted Git rule reader for policy.
func NewGitRuleStore(policy *TrustPolicy, opts ...GitRuleStoreOption) *GitRuleStore {
	s := &GitRuleStore{policy: policy, gitPath: "git"}
	for _, opt := range opts {
		opt(s)
	}
	if s.gitPath == "" {
		s.gitPath = "git"
	}
	return s
}

var _ domain.RuleStore = (*GitRuleStore)(nil)

// VerifyEvidence checks that every evidence reference is a clean,
// repository-relative path to a regular file in the pinned trusted commit.
// The working tree and other repositories are never consulted.
func (s *GitRuleStore) VerifyEvidence(ctx context.Context, ref domain.TrustedRef, evidence []string) error {
	repo, err := s.policy.match(ref)
	if err != nil {
		return err
	}
	if err := s.verifyAnchor(ctx, repo); err != nil {
		return err
	}
	if len(evidence) == 0 {
		return nil
	}
	tree, err := s.listTree(ctx, repo.Root, repo.Commit)
	if err != nil {
		return err
	}
	for _, path := range evidence {
		if err := validateRepoPath(path); err != nil {
			return fmt.Errorf("%w: %v", ErrUnsafePath, err)
		}
		entry, ok := tree[path]
		if !ok {
			return fmt.Errorf("%w: %s", ErrEvidenceMissing, path)
		}
		if !isRegularFile(entry) {
			return fmt.Errorf("%w: evidence path is not a regular file", ErrUnsafePath)
		}
	}
	return nil
}

// Load authorizes ref against the local policy, verifies the pinned commit is
// reachable from the authorized branch, then returns rules read from the Git
// object tree. The working tree and current branch are never read.
func (s *GitRuleStore) Load(ctx context.Context, ref domain.TrustedRef) (domain.RuleSet, error) {
	repo, err := s.policy.match(ref)
	if err != nil {
		return domain.RuleSet{}, err
	}
	authorized := domain.TrustedRef{
		RepoID: repo.RepoID, Root: repo.Root, Commit: repo.Commit, SyncedAt: repo.SyncedAt,
	}
	// Overlap pinned, read-only lookups with Git startup. Neither cache
	// writes nor returned rules are allowed before the anchor is verified.
	anchor := make(chan error, 1)
	go func() { anchor <- s.verifyAnchor(ctx, repo) }()
	if s.cache != nil {
		if set, ok := s.loadCached(ctx, authorized); ok {
			if err := <-anchor; err != nil {
				return domain.RuleSet{}, err
			}
			return set, nil
		}
	}
	set, err := s.loadFromGit(ctx, repo, authorized)
	if anchorErr := <-anchor; anchorErr != nil {
		return domain.RuleSet{}, anchorErr
	}
	if err != nil {
		return domain.RuleSet{}, err
	}
	if s.cache != nil {
		if err := s.storeCached(ctx, set); err != nil && !errors.Is(err, ErrBusy) {
			return domain.RuleSet{}, fmt.Errorf("store: cache trusted rules: %w", err)
		}
	}
	return set, nil
}

func (s *GitRuleStore) loadCached(ctx context.Context, ref domain.TrustedRef) (domain.RuleSet, bool) {
	index, ok, err := s.cache.GetRuleIndex(ctx, ref.RepoID, ref.Commit, RuleParserVersion)
	if err != nil || !ok {
		return domain.RuleSet{}, false
	}
	rules, err := rulesFromIndex(index)
	if err != nil {
		return domain.RuleSet{}, false
	}
	return domain.RuleSet{Ref: ref, Digest: index.RulesetDigest, Rules: rules}, true
}

func (s *GitRuleStore) storeCached(ctx context.Context, set domain.RuleSet) error {
	entries := make([]RuleIndexEntry, 0, len(set.Rules))
	for _, rule := range set.Rules {
		raw, err := json.Marshal(rule)
		if err != nil {
			return err
		}
		entries = append(entries, RuleIndexEntry{
			RuleID: rule.ID, Revision: rule.Revision, RuleDigest: rule.Digest, RuleJSON: string(raw),
		})
	}
	return s.cache.ReplaceRuleIndex(ctx, RuleIndex{
		RepoID: set.Ref.RepoID, Commit: set.Ref.Commit, ParserVersion: RuleParserVersion,
		RulesetDigest: set.Digest, Rules: entries,
	})
}

func rulesFromIndex(index RuleIndex) ([]domain.Rule, error) {
	if len(index.Rules) == 0 || index.RulesetDigest == "" {
		return nil, ErrIndexCorrupt
	}
	seen := make(map[string]bool, len(index.Rules))
	rules := make([]domain.Rule, 0, len(index.Rules))
	for _, entry := range index.Rules {
		var rule domain.Rule
		if err := json.Unmarshal([]byte(entry.RuleJSON), &rule); err != nil {
			return nil, ErrIndexCorrupt
		}
		if rule.ID != entry.RuleID || rule.Revision != entry.Revision ||
			rule.Digest == "" || rule.Digest != entry.RuleDigest {
			return nil, ErrIndexCorrupt
		}
		digest, err := digestRule(rule)
		if err != nil || digest != rule.Digest {
			return nil, ErrIndexCorrupt
		}
		if err := validateRule(rule); err != nil {
			return nil, ErrIndexCorrupt
		}
		if seen[rule.ID] {
			return nil, ErrIndexCorrupt
		}
		seen[rule.ID] = true
		rules = append(rules, normalizeRule(rule))
	}
	sort.Slice(rules, func(i, j int) bool { return rules[i].ID < rules[j].ID })
	if digestRuleSet(rules) != index.RulesetDigest {
		return nil, ErrIndexCorrupt
	}
	return rules, nil
}

func (s *GitRuleStore) loadFromGit(ctx context.Context, repo TrustedRepository, ref domain.TrustedRef) (domain.RuleSet, error) {
	// Both commands use the same immutable commit, never HEAD. Validate
	// the exact manifest path and its file mode before decoding the blob.
	type blob struct {
		raw []byte
		err error
	}
	result := make(chan blob, 1)
	go func() {
		raw, err := s.git(ctx, repo.Root, "cat-file", "blob", repo.Commit+":"+RulesManifestPath)
		result <- blob{raw, err}
	}()
	tree, err := s.listTree(ctx, repo.Root, repo.Commit)
	data := <-result
	if err != nil {
		return domain.RuleSet{}, err
	}
	manifest, ok := tree[RulesManifestPath]
	if !ok {
		return domain.RuleSet{}, fmt.Errorf("%w: %s at %s", ErrRulesMissing, RulesManifestPath, repo.Commit)
	}
	if !isRegularFile(manifest) {
		return domain.RuleSet{}, fmt.Errorf("%w: rules manifest is not a regular file", ErrUnsafePath)
	}
	if data.err != nil {
		return domain.RuleSet{}, fmt.Errorf("store: read trusted rules manifest: %w", data.err)
	}
	rules, err := decodeRuleManifest(data.raw)
	if err != nil {
		return domain.RuleSet{}, err
	}
	for _, rule := range rules {
		if err := validateRuleTreePaths(rule, tree); err != nil {
			return domain.RuleSet{}, err
		}
	}
	return domain.RuleSet{Ref: ref, Digest: digestRuleSet(rules), Rules: rules}, nil
}

type gitTreeEntry struct {
	mode   string
	kind   string
	object string
}

func isRegularFile(entry gitTreeEntry) bool {
	return entry.kind == "blob" && (entry.mode == "100644" || entry.mode == "100755")
}

func validateRuleTreePaths(rule domain.Rule, tree map[string]gitTreeEntry) error {
	for _, watchPath := range rule.WatchPaths {
		entry, ok := tree[watchPath]
		if !ok {
			// A missing watched file is not a trust error; fact collection
			// keeps that field unknown instead of inventing a value.
			continue
		}
		if !isRegularFile(entry) {
			return fmt.Errorf("%w: rule %q watch_path %q is %s (%s)",
				ErrUnsafePath, rule.ID, watchPath, entry.mode, entry.kind)
		}
	}
	return nil
}

func (s *GitRuleStore) listTree(ctx context.Context, root, commit string) (map[string]gitTreeEntry, error) {
	raw, err := s.git(ctx, root, "ls-tree", "-r", "-z", commit)
	if err != nil {
		return nil, fmt.Errorf("store: list trusted tree: %w", err)
	}
	tree := make(map[string]gitTreeEntry)
	for len(raw) > 0 {
		zero := bytes.IndexByte(raw, 0)
		if zero < 0 {
			return nil, errors.New("store: malformed git ls-tree output")
		}
		record := raw[:zero]
		raw = raw[zero+1:]
		if len(record) == 0 {
			continue
		}
		tab := bytes.IndexByte(record, '\t')
		if tab < 0 {
			return nil, errors.New("store: malformed git ls-tree output")
		}
		fields := strings.Fields(string(record[:tab]))
		if len(fields) != 3 {
			return nil, errors.New("store: malformed git ls-tree output")
		}
		path := string(record[tab+1:])
		if _, exists := tree[path]; exists {
			return nil, fmt.Errorf("store: duplicate path %q in git tree", path)
		}
		tree[path] = gitTreeEntry{mode: fields[0], kind: fields[1], object: fields[2]}
	}
	return tree, nil
}

func (s *GitRuleStore) verifyAnchor(ctx context.Context, repo TrustedRepository) error {
	// Resolve the trusted ref to a commit and verify the worktree root in
	// one process. A cache hit still performs this check on every request.
	branchRef := "refs/heads/" + repo.Branch
	out, err := s.git(ctx, repo.Root, "rev-parse", "--show-toplevel", "--verify", "--quiet", branchRef+"^{commit}")
	if err != nil {
		return fmt.Errorf("%w: cannot verify repository root and trusted branch: %v", ErrUntrusted, err)
	}
	top, tip, ok := strings.Cut(strings.TrimSuffix(string(out), "\n"), "\n")
	tip = strings.TrimSuffix(tip, "\r")
	if !ok || !commitPattern.MatchString(tip) {
		return fmt.Errorf("%w: unexpected repository identity", ErrUntrusted)
	}
	topPath, err := canonicalPath(strings.TrimSuffix(top, "\r"))
	if err != nil || !samePath(topPath, repo.Root) {
		return fmt.Errorf("%w: root is not the authorized repository top level", ErrUntrusted)
	}
	// ^{commit} already established the object type. A commit is always
	// reachable from itself. Never use this shortcut for an older pin.
	if tip == repo.Commit {
		return nil
	}

	commitOut, err := s.git(ctx, repo.Root, "rev-parse", "--verify", "--quiet", repo.Commit+"^{commit}")
	if err != nil || !strings.EqualFold(strings.TrimSpace(string(commitOut)), repo.Commit) {
		return fmt.Errorf("%w: pinned commit is unavailable", ErrUntrusted)
	}

	if _, err := s.git(ctx, repo.Root, "merge-base", "--is-ancestor", repo.Commit, tip); err != nil {
		if gitExitCode(err) == 1 {
			return fmt.Errorf("%w: pinned commit is not reachable from trusted branch", ErrUntrusted)
		}
		return fmt.Errorf("store: verify trusted branch ancestry: %w", err)
	}
	return nil
}

type gitError struct {
	args   []string
	err    error
	stderr string
}

func (e *gitError) Error() string {
	message := "git " + strings.Join(e.args, " ") + ": " + e.err.Error()
	if e.stderr != "" {
		message += ": " + e.stderr
	}
	return message
}

func (e *gitError) Unwrap() error { return e.err }

func gitExitCode(err error) int {
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode()
	}
	return -1
}

func (s *GitRuleStore) git(ctx context.Context, root string, args ...string) ([]byte, error) {
	all := append([]string{"-C", root}, args...)
	cmd := exec.CommandContext(ctx, s.gitPath, all...)
	cmd.Env = []string{"GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0", "GIT_NO_REPLACE_OBJECTS=1", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull}
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(strings.ToUpper(entry), "GIT_") {
			cmd.Env = append(cmd.Env, entry)
		}
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		message := strings.TrimSpace(stderr.String())
		if len(message) > 4096 {
			message = message[:4096]
		}
		return nil, &gitError{args: append([]string{"git"}, all...), err: err, stderr: message}
	}
	return stdout.Bytes(), nil
}
