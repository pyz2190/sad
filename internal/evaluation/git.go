package evaluation

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"slices"
	"strings"

	"github.com/pyz2190/sad/internal/domain"
)

const (
	samplePath   = "testdata/checkout/fixture/.devcontext/rules.json"
	manifestPath = ".devcontext/rules.json"
	fixturePath  = "testdata/payment/payment_valid.json"
	c48Path      = "testdata/payment/C48.jsonl"
)

var sha = regexp.MustCompile("^[0-9a-f]{40}([0-9a-f]{24})?$")
var extra = regexp.MustCompile("^[.]devcontext/cases/[A-Za-z0-9_-]+[.]jsonl$")

type view struct {
	ctx  context.Context
	root string
}

func (v view) git(args ...string) ([]byte, error) {
	cmd := exec.CommandContext(v.ctx, "git", append([]string{"--no-replace-objects", "-C", v.root}, args...)...)
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	const max = 4 << 20
	b, readErr := io.ReadAll(io.LimitReader(pipe, max+1))
	if readErr != nil || len(b) > max {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, fmt.Errorf("git object limit exceeded")
	}
	if err := cmd.Wait(); err != nil {
		return nil, fmt.Errorf("cannot read %s from Git", args[0])
	}
	return b, nil
}

// Use raw tree modes, names and object IDs. No checkout, textconv, replacement
// refs, filters, hooks, symlink traversal, candidate script or environment file.
type tree map[string]string

func (v view) tree(commit string) (tree, error) {
	if !sha.MatchString(commit) {
		return nil, fmt.Errorf("full commit SHA required")
	}
	kind, err := v.git("cat-file", "-t", commit)
	if err != nil || string(kind) != "commit\n" {
		return nil, fmt.Errorf("not a commit %s", commit)
	}
	data, err := v.git("ls-tree", "-rz", commit)
	if err != nil {
		return nil, err
	}
	out := tree{}
	for _, line := range strings.Split(string(data), "\x00") {
		if line == "" {
			continue
		}
		obj, path, ok := strings.Cut(line, "\t")
		if !ok {
			return nil, fmt.Errorf("bad git tree")
		}
		out[path] = obj
	}
	return out, nil
}

func (v view) read(t tree, path string) ([]byte, error) {
	id, ok := strings.CutPrefix(t[path], "100644 blob ")
	if !ok || !sha.MatchString(id) {
		return nil, fmt.Errorf("missing or non-regular file: %q", path)
	}
	return v.git("cat-file", "blob", id)
}

func protected(path string, allowRuntime bool) bool {
	for _, prefix := range []string{"internal/builder/", "internal/matcher/", "internal/policy/"} {
		if strings.HasPrefix(path, prefix) {
			return !allowRuntime || !strings.HasSuffix(path, ".go")
		}
	}
	for _, prefix := range []string{"internal/evaluation/", "internal/domain/", "internal/store/", "internal/gate/", "cmd/devcontext/", "testdata/payment/", "testdata/checkout/", "contracts/v1/", ".github/workflows/", ".github/actions/"} {
		if strings.HasPrefix(path, prefix) {
			return true
		}
	}
	switch path {
	case "go.mod", "go.sum", "go.work", "go.work.sum", ".gitattributes":
		return true
	}
	return false
}

func validateTrees(base, head tree, path string) error {
	// Pure runtime maintenance still runs the full suite with the base checker.
	// Keep rules and all new case inputs separate from runtime edits.
	unchangedInputs := base[path] == head[path]
	for name, obj := range head {
		if extra.MatchString(name) && base[name] != obj {
			unchangedInputs = false
			break
		}
	}
	regularOrAbsent := func(obj string) bool {
		return obj == "" || strings.HasPrefix(obj, "100644 blob ")
	}
	restricted := func(name string) bool {
		allowRuntime := unchangedInputs && regularOrAbsent(base[name]) && regularOrAbsent(head[name])
		return protected(name, allowRuntime) || strings.HasPrefix(name, ".devcontext/")
	}
	for name, obj := range base {
		if name != path && head[name] != obj && restricted(name) {
			return fmt.Errorf("protected input changed: %q", name)
		}
	}
	for name := range head {
		if _, exists := base[name]; exists || name == path || extra.MatchString(name) {
			continue
		}
		if restricted(name) {
			return fmt.Errorf("unexpected protected input: %q", name)
		}
	}
	return nil
}

func (v view) cases(base, head tree) ([]domain.Case, error) {
	files := []string{c48Path}
	for name := range head {
		if extra.MatchString(name) {
			files = append(files, name)
		}
	}
	if len(files) > 64 {
		return nil, fmt.Errorf("too many case files")
	}
	slices.Sort(files)
	cases := matrix()
	total := 0
	for _, path := range files {
		source := base
		if _, ok := base[path]; !ok {
			source = head
		}
		raw, err := v.read(source, path)
		if err != nil {
			return nil, err
		}
		total += len(raw)
		if total > 1<<20 || len(bytes.TrimSpace(raw)) == 0 {
			return nil, fmt.Errorf("invalid case file size")
		}
		for _, line := range bytes.Split(bytes.TrimSpace(raw), []byte("\n")) {
			var c domain.Case
			if err := decode(line, &c); err != nil {
				return nil, fmt.Errorf("invalid case in %q: %w", path, err)
			}
			if len(cases) >= 1024 {
				return nil, fmt.Errorf("case limit exceeded")
			}
			cases = append(cases, c)
		}
	}
	return cases, nil
}
