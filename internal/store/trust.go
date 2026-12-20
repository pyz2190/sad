package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/pyz2190/sad/internal/domain"
)

// TrustConfigVersion is the only trust configuration version understood here.
const TrustConfigVersion = 1

var commitPattern = regexp.MustCompile(`^[0-9a-f]{40}(?:[0-9a-f]{24})?$`)

// TrustPolicy is local configuration kept outside every repository it trusts.
type TrustPolicy struct {
	Version      int                 `json:"v"`
	Repositories []TrustedRepository `json:"repositories"`
}

// TrustedRepository pins one repository path and one commit on a branch.
type TrustedRepository struct {
	RepoID   string    `json:"repo_id"`
	Root     string    `json:"root"`
	Branch   string    `json:"branch"`
	Commit   string    `json:"commit"`
	SyncedAt time.Time `json:"synced_at"`
}

// LoadTrustPolicy reads a local trust configuration from outside the
// repositories it authorizes. Unknown fields, duplicate repository ids,
// relative paths, abbreviated commits and missing fields are rejected.
func LoadTrustPolicy(path string) (*TrustPolicy, error) {
	absPath, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("store: resolve trust policy path: %w", err)
	}
	raw, err := os.ReadFile(absPath)
	if err != nil {
		return nil, fmt.Errorf("store: read trust policy: %w", err)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var policy TrustPolicy
	if err := decoder.Decode(&policy); err != nil {
		return nil, fmt.Errorf("store: decode trust policy: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return nil, errors.New("store: trust policy has trailing data")
	}
	if err := normalizeTrustPolicy(&policy, absPath); err != nil {
		return nil, err
	}
	return &policy, nil
}

func normalizeTrustPolicy(policy *TrustPolicy, configPath string) error {
	if policy.Version != TrustConfigVersion {
		return fmt.Errorf("store: unsupported trust policy version %d", policy.Version)
	}
	if len(policy.Repositories) == 0 {
		return errors.New("store: trust policy has no repositories")
	}
	config := ""
	if configPath != "" {
		var err error
		config, err = canonicalPath(configPath)
		if err != nil {
			return fmt.Errorf("store: resolve trust policy path: %w", err)
		}
	}

	seen := make(map[string]bool, len(policy.Repositories))
	for i := range policy.Repositories {
		repo := &policy.Repositories[i]
		if repo.RepoID == "" {
			return errors.New("store: trust policy repository id is empty")
		}
		if seen[repo.RepoID] {
			return fmt.Errorf("store: duplicate trusted repository id %q", repo.RepoID)
		}
		seen[repo.RepoID] = true

		if repo.Root == "" {
			return fmt.Errorf("store: trusted repository %q has no root", repo.RepoID)
		}
		if !filepath.IsAbs(repo.Root) {
			if configPath == "" {
				return fmt.Errorf("store: trusted repository %q root must be absolute", repo.RepoID)
			}
			repo.Root = filepath.Join(filepath.Dir(configPath), repo.Root)
		}
		root, err := canonicalPath(repo.Root)
		if err != nil {
			return fmt.Errorf("store: resolve trusted repository %q root: %w", repo.RepoID, err)
		}
		info, err := os.Stat(root)
		if err != nil {
			return fmt.Errorf("store: stat trusted repository %q root: %w", repo.RepoID, err)
		}
		if !info.IsDir() {
			return fmt.Errorf("store: trusted repository %q root is not a directory", repo.RepoID)
		}
		repo.Root = root

		if repo.Branch == "" || strings.HasPrefix(repo.Branch, "-") ||
			strings.Contains(repo.Branch, "..") || strings.ContainsAny(repo.Branch, " \t\r\n") {
			return fmt.Errorf("store: trusted repository %q has an invalid branch", repo.RepoID)
		}
		repo.Commit = strings.ToLower(repo.Commit)
		if !commitPattern.MatchString(repo.Commit) {
			return fmt.Errorf("store: trusted repository %q must pin a full commit id", repo.RepoID)
		}
		if repo.SyncedAt.IsZero() {
			return fmt.Errorf("store: trusted repository %q has no synced_at", repo.RepoID)
		}
		repo.SyncedAt = repo.SyncedAt.UTC()

		if config != "" && pathWithin(repo.Root, config) {
			return fmt.Errorf("store: trust policy must be stored outside repository %q", repo.RepoID)
		}
	}
	return nil
}

// Ref returns the authorized reference for repoID.
func (p *TrustPolicy) Ref(repoID string) (domain.TrustedRef, bool) {
	if p == nil {
		return domain.TrustedRef{}, false
	}
	for _, repo := range p.Repositories {
		if repo.RepoID == repoID {
			return domain.TrustedRef{
				RepoID: repo.RepoID, Root: repo.Root, Commit: repo.Commit, SyncedAt: repo.SyncedAt,
			}, true
		}
	}
	return domain.TrustedRef{}, false
}

// match checks that ref is one of the refs pinned by this local policy.
func (p *TrustPolicy) match(ref domain.TrustedRef) (TrustedRepository, error) {
	if p == nil || ref.RepoID == "" || ref.Root == "" || ref.Commit == "" || ref.SyncedAt.IsZero() {
		return TrustedRepository{}, fmt.Errorf("%w: incomplete trusted reference", ErrUntrusted)
	}
	for _, repo := range p.Repositories {
		if repo.RepoID != ref.RepoID {
			continue
		}
		root, err := canonicalPath(ref.Root)
		if err != nil || !samePath(root, repo.Root) {
			return TrustedRepository{}, fmt.Errorf("%w: repository root is not the authorized root", ErrUntrusted)
		}
		if !strings.EqualFold(ref.Commit, repo.Commit) {
			return TrustedRepository{}, fmt.Errorf("%w: commit is not the authorized pinned commit", ErrUntrusted)
		}
		return repo, nil
	}
	return TrustedRepository{}, fmt.Errorf("%w: repository is not in the local trust policy", ErrUntrusted)
}

func canonicalPath(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", err
	}
	return filepath.Clean(resolved), nil
}

func samePath(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func pathWithin(base, target string) bool {
	base = filepath.Clean(base)
	target = filepath.Clean(target)
	if runtime.GOOS == "windows" {
		base = strings.ToLower(base)
		target = strings.ToLower(target)
	}
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}
