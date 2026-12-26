package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/pyz2190/sad/internal/builder"
	"github.com/pyz2190/sad/internal/gate"
	"github.com/pyz2190/sad/internal/providers"
)

var observationKey = regexp.MustCompile("^[a-zA-Z0-9_][a-zA-Z0-9_./:@-]{0,127}$")
var commitSHA = regexp.MustCompile("^[a-f0-9]{40}([a-f0-9]{24})?$")

func publishObservation(home, name string, value any) error {
	file, err := os.CreateTemp(home, ".observation-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	err = json.NewEncoder(file).Encode(value)
	if err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(file.Name(), filepath.Join(home, name))
}

func collectCommand(ctx context.Context, home string, g *gate.DeliveryGate, args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New("collect ci|workspace|proof --repo <id>")
	}
	source := args[0]
	f := flag.NewFlagSet("collect", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	repo := f.String("repo", "", "repository")
	path := f.String("path", "", "tracked file")
	stage := f.String("stage", "", "current stage")
	engine := f.String("engine", "", "runtime engine, empty when unknown")
	rule := f.String("rule", "", "proof's rule")
	if err := f.Parse(args[1:]); err != nil {
		return err
	}
	ref, ok := g.Policy.Ref(*repo)
	if !ok || !inRepo(ref) || f.NArg() != 0 {
		return errors.New("invalid collection scope")
	}
	if source != "workspace" && source != "ci" && source != "proof" {
		return errors.New("invalid source")
	}
	now := g.Clock.Now()
	if ref.SyncedAt.After(now) || now.Sub(ref.SyncedAt) > gate.FreshnessWindow {
		return errors.New("sync required")
	}
	set, err := g.Rules.Load(ctx, ref)
	if err != nil {
		return err
	}
	// Only the operator-controlled inbox may supply CI or verification results.
	inbox := filepath.Join(home, "inbox")
	if source != "workspace" {
		st, err := os.Lstat(inbox)
		if err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
			return errors.New("trusted inbox required")
		}
	}
	name := source + ".json"
	dest := filepath.Join(home, name)
	src := filepath.Join(inbox, name)
	var previous struct {
		Sequence uint64 `json:"sequence"`
	}
	if b, err := readLocal(dest); err == nil {
		if json.Unmarshal(b, &previous) != nil {
			return errors.New("invalid previous observation")
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	fresh := func(observed, expires time.Time) bool { return !observed.After(now) && expires.After(now) }
	var requested uint64
	var build func(uint64) any
	switch source {
	case "ci":
		ci, err := (providers.CIProvider{File: src}).Read()
		if err != nil || ci.Repo != *repo || !fresh(ci.ObservedAt, ci.ExpiresAt) || !commitSHA.MatchString(ci.FailureRevision) {
			return errors.New("untrusted or stale CI material")
		}
		for _, v := range []string{ci.FailureRef, ci.Operation, ci.Test, ci.JobID, ci.RunID, ci.JobAttempt} {
			if !observationKey.MatchString(v) {
				return errors.New("invalid CI identity")
			}
		}
		for _, v := range []string{ci.DBEngine, ci.StackTag, ci.ErrorCode} {
			if v != "" && !observationKey.MatchString(v) {
				return errors.New("invalid CI feature")
			}
		}
		if !gitObservation(ctx, ref.Root, "cat-file", "-e", ci.FailureRevision+"^{commit}") {
			return errors.New("CI commit unavailable")
		}
		requested = ci.Sequence
		build = func(uint64) any { return ci }
	case "workspace", "proof":
		ci, err := (providers.CIProvider{File: filepath.Join(home, "ci.json")}).Read()
		if err != nil || ci.Repo != *repo || ci.Withdrawn || !fresh(ci.ObservedAt, ci.ExpiresAt) {
			return errors.New("collect current CI material first")
		}
		if source == "workspace" {
			if !observationKey.MatchString(*stage) || (*engine != "" && !observationKey.MatchString(*engine)) || !filepath.IsLocal(*path) || filepath.ToSlash(filepath.Clean(*path)) != *path || strings.ContainsAny(*path, "\\:") {
				return errors.New("unsafe workspace fields")
			}
			if _, err := builder.DependencyDigest(ref.Root, ci.Operation, ci.Test, []string{*path}); err != nil || !gitObservation(ctx, ref.Root, "--literal-pathspecs", "ls-files", "--error-unmatch", "--", *path) {
				return errors.New("a real tracked file is required")
			}
			build = func(seq uint64) any {
				return providers.WorkspaceObservation{Version: 1, Repo: *repo, Operation: ci.Operation, Test: ci.Test, Stage: *stage, RuntimeDBEngine: *engine, Path: *path, Sequence: seq, ObservedAt: now, ExpiresAt: now.Add(15 * time.Minute)}
			}
		} else {
			p, err := (providers.ProofProvider{Root: ref.Root, File: src}).Read()
			if err != nil || p.Repo != *repo || p.Operation != ci.Operation || p.Test != ci.Test || !fresh(p.ObservedAt, p.ExpiresAt) || (!p.Withdrawn && p.RetrySafe == nil) {
				return errors.New("invalid proof scope or time")
			}
			var paths []string
			for _, r := range set.Rules {
				if r.ID == *rule && r.Project == *repo {
					paths = r.WatchPaths
				}
			}
			digest, err := builder.DependencyDigest(ref.Root, ci.Operation, ci.Test, paths)
			if err != nil || digest != p.Digest {
				return errors.New("proof dependency changed")
			}
			requested = p.Sequence
			build = func(uint64) any { return p }
		}
	}
	var seq uint64
	err = g.State.ExportObservation(ctx, *repo, source, previous.Sequence, requested, func(n uint64) error {
		seq = n
		return publishObservation(home, name, build(n))
	})
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(map[string]any{"repo": *repo, "stream": source, "sequence": seq})
}

func gitObservation(ctx context.Context, root string, args ...string) bool {
	cmd := exec.CommandContext(ctx, "git", append([]string{"--no-replace-objects", "-C", root}, args...)...)
	cmd.Env = []string{"GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull}
	for _, v := range os.Environ() {
		if !strings.HasPrefix(strings.ToUpper(v), "GIT_") {
			cmd.Env = append(cmd.Env, v)
		}
	}
	return cmd.Run() == nil
}
