package store

import (
	"bytes"
	"compress/zlib"
	"context"
	"crypto/sha1" // Git's existing SHA-1 object format only
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/pyz2190/sad/internal/domain"
)

// SyncVerified runs Git for the full trust, tree, path and evidence checks.
// The optional anchor binds their result to a specific repository layout
// and manifest object. It contains neither rules nor parsed rule data.
func (s *GitRuleStore) SyncVerified(ctx context.Context, ref domain.TrustedRef, now time.Time) (ActivationSummary, error) {
	if s.cache == nil {
		return ActivationSummary{}, errors.New("sync needs a state store")
	}
	repo, err := s.policy.match(ref)
	if err != nil {
		return ActivationSummary{}, err
	}
	if !ref.SyncedAt.Equal(repo.SyncedAt) {
		return ActivationSummary{}, ErrUntrusted
	}
	before := anchorIdentity(repo)
	fresh := *s
	fresh.cache = nil // a previous index must never certify its own replacement
	set, err := fresh.Load(ctx, ref)
	if err != nil {
		return ActivationSummary{}, err
	}
	var paths []string
	for _, r := range set.Rules {
		paths = append(paths, r.Evidence...)
	}
	if err := s.VerifyEvidence(ctx, ref, paths); err != nil {
		return ActivationSummary{}, err
	}
	var anchor string
	if before != "" && s.gitPath == "git" {
		out, err := s.git(ctx, repo.Root, "rev-parse", "--verify", repo.Commit+":"+RulesManifestPath)
		id := strings.TrimSpace(string(out))
		if err == nil && commitPattern.MatchString(id) && before == anchorIdentity(repo) {
			anchor = before + ":" + id
		}
	}
	if err := s.storeCached(ctx, set); err != nil && !errors.Is(err, ErrBusy) {
		return ActivationSummary{}, err
	}
	return s.cache.activateRules(ctx, ref, set, now, anchor)
}

// LoadActive is only used for delivery. Regular Load (including the sync,
// draft and proof paths) remains a full Git read. Any uncertainty goes
// through Git, including packed refs, older pins, worktrees and migrations.
func (s *GitRuleStore) LoadActive(ctx context.Context, ref domain.TrustedRef) (domain.RuleSet, error) {
	repo, err := s.policy.match(ref)
	if err != nil {
		return domain.RuleSet{}, err
	}
	if s.cache != nil && s.gitPath == "git" {
		authorized := domain.TrustedRef{RepoID: repo.RepoID, Root: repo.Root, Commit: repo.Commit, SyncedAt: repo.SyncedAt}
		if set, ok := s.fromAnchor(ctx, repo, authorized); ok {
			return set, nil
		}
	}
	return s.Load(ctx, ref)
}

func (s *GitRuleStore) fromAnchor(ctx context.Context, repo TrustedRepository, ref domain.TrustedRef) (domain.RuleSet, bool) {
	var saved, digest string
	err := s.cache.db.QueryRowContext(ctx, `SELECT git_anchor,ruleset_digest FROM repo_state
 WHERE repo_id=? AND active_commit=? AND synced_at=? AND git_anchor!=''`, ref.RepoID, ref.Commit, encodeTime(ref.SyncedAt)).Scan(&saved, &digest)
	if err != nil {
		return domain.RuleSet{}, false
	}
	identity, blob, ok := strings.Cut(saved, ":")
	if !ok || identity == "" || !commitPattern.MatchString(blob) || anchorIdentity(repo) != identity {
		return domain.RuleSet{}, false
	}
	if set, ok := s.loadCached(ctx, ref); ok && set.Digest == digest {
		return set, true
	}
	// Cold index: fetch and parse the pinned blob from Git's object database.
	// A changed manifest, parser, or watch list cannot reuse a previous check.
	raw, ok := looseObject(filepath.Join(repo.Root, ".git", "objects"), blob, "blob", 8<<20)
	if !ok {
		return domain.RuleSet{}, false
	}
	rules, err := decodeRuleManifest(raw)
	if err != nil || digestRuleSet(rules) != digest {
		return domain.RuleSet{}, false
	}
	set := domain.RuleSet{Ref: ref, Digest: digest, Rules: rules}
	if err := s.storeCached(ctx, set); err != nil && !errors.Is(err, ErrBusy) {
		return domain.RuleSet{}, false
	}
	return set, true
}

// Only direct branch tips in a regular .git directory qualify. Re-read all
// relevant metadata, including the commit object, on each invocation. No
// timestamp or directory mtime is used as an authorization decision.
func anchorIdentity(repo TrustedRepository) string {
	branch := repo.Branch
	if !filepath.IsLocal(branch) || filepath.ToSlash(filepath.Clean(branch)) != branch || strings.ContainsAny(branch, "\\:") || branch == "." {
		return ""
	}
	git := filepath.Join(repo.Root, ".git")
	if !ownedByCaller(repo.Root) || !ownedByCaller(git) {
		return ""
	}
	objects := filepath.Join(git, "objects")
	for _, p := range []string{git, objects, filepath.Join(git, "refs"), filepath.Join(git, "refs", "heads")} {
		if !plainDirectory(p) {
			return ""
		}
	}
	for _, p := range []string{"commondir", "config.worktree"} {
		if _, err := os.Lstat(filepath.Join(git, p)); !os.IsNotExist(err) {
			return ""
		}
	}
	config := smallRegular(filepath.Join(git, "config"), 128<<10)
	lower := bytes.ToLower(config)
	if len(config) == 0 || bytes.Contains(lower, []byte("include")) || bytes.Contains(lower, []byte("extensions")) || bytes.Contains(lower, []byte("worktree")) {
		return ""
	}
	head := smallRegular(filepath.Join(git, "HEAD"), 4096)
	if string(head) != "ref: refs/heads/"+branch+"\n" {
		return ""
	}
	path := filepath.Join(git, "refs", "heads")
	parts := strings.Split(branch, "/")
	for _, part := range parts[:len(parts)-1] {
		path = filepath.Join(path, part)
		if !plainDirectory(path) {
			return ""
		}
	}
	tip := smallRegular(filepath.Join(path, parts[len(parts)-1]), 128)
	if string(tip) != repo.Commit+"\n" {
		return ""
	}
	if _, ok := looseObject(objects, repo.Commit, "commit", 1<<20); !ok {
		return ""
	}
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00%s\x00%s\x00%s\x00%s\x00", RuleParserVersion, repo.RepoID, repo.Root, branch, repo.Commit)
	h.Write(config)
	return hex.EncodeToString(h.Sum(nil))
}

func plainDirectory(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.IsDir() && info.Mode()&os.ModeSymlink == 0
}

func smallRegular(path string, limit int64) []byte {
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size() > limit {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	if actual, err := f.Stat(); err != nil || !os.SameFile(st, actual) {
		return nil
	}
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(raw)) != st.Size() {
		return nil
	}
	return raw
}

// Git loose objects are zlib("type size\x00" + payload). Check the entire
// header and object id before consuming bytes. Never resolve a worktree path.
func looseObject(objects, id, kind string, limit int64) ([]byte, bool) {
	if !commitPattern.MatchString(id) {
		return nil, false
	}
	dir := filepath.Join(objects, id[:2])
	if !plainDirectory(dir) {
		return nil, false
	}
	raw := smallRegular(filepath.Join(dir, id[2:]), limit+65536)
	z, err := zlib.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil, false
	}
	defer z.Close()
	data, err := io.ReadAll(io.LimitReader(z, limit+65))
	if err != nil {
		return nil, false
	}
	header, payload, ok := bytes.Cut(data, []byte{0})
	if !ok || int64(len(payload)) > limit || string(header) != fmt.Sprintf("%s %d", kind, len(payload)) {
		return nil, false
	}
	if len(id) == 40 {
		sum := sha1.Sum(data)
		return payload, hex.EncodeToString(sum[:]) == id
	}
	sum := sha256.Sum256(data)
	return payload, hex.EncodeToString(sum[:]) == id
}
