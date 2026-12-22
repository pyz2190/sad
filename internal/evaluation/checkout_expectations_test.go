// Package evaluation_test holds the independent expectations for the checkout
// sample. Expected values are authored by the case author and never derived
// from the matcher or from candidate rules.
package evaluation_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/pyz2190/sad/internal/domain"
	"github.com/pyz2190/sad/internal/matcher"
	"github.com/pyz2190/sad/internal/policy"
	"github.com/pyz2190/sad/internal/store"
)

const (
	checkoutRepoDir = "../../testdata/checkout/fixture"
	paymentValid    = "../../testdata/payment/payment_valid.json"
	c48File         = "../../testdata/payment/C48.jsonl"
)

// expectedRuleIDs is the independent rule list of the checkout manifest.
var expectedRuleIDs = []string{
	"payment.currency_rounding",
	"payment.lock_timeout",
	"payment.retry",
	"payment.schema_migration",
	"payment.webhook_signature",
}

// c48SHA256 pins testdata/payment/C48.jsonl. The counterexample must stay
// unchanged.
const c48SHA256 = "a13a920e03f98bd79abfd2a9d6e745b6c8b57e81caff4af35ed32e73b797e668"

func snapshotFromFields(fields map[string]string) domain.Snapshot {
	s := domain.Snapshot{Fields: map[string]domain.ResolvedFact{}}
	for key, value := range fields {
		if value != "" {
			s.Fields[key] = domain.ResolvedFact{Verified: true, Value: value}
		}
	}
	return s
}

func loadPaymentFields(t *testing.T) map[string]string {
	t.Helper()
	raw, err := os.ReadFile(paymentValid)
	if err != nil {
		t.Fatalf("read payment_valid.json: %v", err)
	}
	var fields map[string]string
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatalf("decode payment_valid.json: %v", err)
	}
	return fields
}

func findRule(t *testing.T, set domain.RuleSet, id string) domain.Rule {
	t.Helper()
	for _, rule := range set.Rules {
		if rule.ID == id {
			return rule
		}
	}
	t.Fatalf("rule %q missing from trusted ruleset", id)
	return domain.Rule{}
}

// runGit runs one git command in dir and returns trimmed output. Caller
// GIT_* variables are removed so repository discovery and configuration stay
// confined to dir.
func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(checkoutGoEnv(), "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// initCheckoutRepo copies the sample into a fresh Git repository with the
// fixed commit on main. variantFile selects variants/charge_bad.go.txt or
// variants/charge_fixed.go.txt and is materialised as service/payment/charge.go.
// It returns the repository root and the commit SHA.
func initCheckoutRepo(t *testing.T, variantFile string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	src, err := filepath.Abs(checkoutRepoDir)
	if err != nil {
		t.Fatal(err)
	}
	err = filepath.WalkDir(src, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		if strings.HasPrefix(filepath.ToSlash(rel), "variants/") {
			if d.IsDir() {
				return nil
			}
			if filepath.Base(rel) != variantFile {
				return nil
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			target := filepath.Join(dir, "service", "payment", "charge.go")
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			return os.WriteFile(target, raw, 0o644)
		}
		target := filepath.Join(dir, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, raw, 0o644)
	})
	if err != nil {
		t.Fatalf("copy checkout sample: %v", err)
	}
	runGit(t, dir, "init", "-b", "main")
	runGit(t, dir, "config", "user.name", "DevContext Test")
	runGit(t, dir, "config", "user.email", "devcontext@example.invalid")
	runGit(t, dir, "config", "commit.gpgsign", "false")
	runGit(t, dir, "config", "core.autocrlf", "false")
	runGit(t, dir, "add", "-A")
	runGit(t, dir, "commit", "--quiet", "-m", "checkout sample")
	return dir, runGit(t, dir, "rev-parse", "HEAD")
}

// writeTrustPolicy writes a trust policy outside the trusted repository.
func writeTrustPolicy(t *testing.T, repoDir, commit string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "trust.json")
	policy := store.TrustPolicy{
		Version: store.TrustConfigVersion,
		Repositories: []store.TrustedRepository{{
			RepoID:   "checkout",
			Root:     repoDir,
			Branch:   "main",
			Commit:   commit,
			SyncedAt: time.Date(2026, 12, 20, 3, 0, 0, 0, time.UTC),
		}},
	}
	raw, err := json.MarshalIndent(policy, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// loadTrustedRules builds the checkout repo, pins it in a local trust policy
// and loads .devcontext/rules.json through the real Git loader.
func loadTrustedRules(t *testing.T, commitFile string) (domain.RuleSet, string) {
	t.Helper()
	repoDir, commit := initCheckoutRepo(t, commitFile)
	trustPath := writeTrustPolicy(t, repoDir, commit)
	trusted, err := store.LoadTrustPolicy(trustPath)
	if err != nil {
		t.Fatalf("LoadTrustPolicy: %v", err)
	}
	ref, ok := trusted.Ref("checkout")
	if !ok {
		t.Fatal("trust policy has no checkout ref")
	}
	ruleStore := newCheckoutStore(t, trusted)
	set, err := ruleStore.Load(context.Background(), ref)
	if err != nil {
		t.Fatalf("GitRuleStore.Load: %v", err)
	}
	return set, repoDir
}

// checkoutGenerator is the one-click generator shipped in testdata/checkout.
const checkoutGenerator = "../../testdata/checkout/generate.ps1"

// fixedSHAs are the full commit ids produced by generate.ps1 on the
// documented environment. They are written down by the case author from the
// fixture inputs (fixed identity, date, LF files, sha1 object format), not
// copied from a candidate rule or matcher output.
const (
	checkoutBadSHA      = "9390f8f48b59d9f79f5d6cbb950dc50084ceb614"
	checkoutFixedSHA    = "d26821896b401d8ad912059d9e6d8715464bcdd3"
	checkoutBadTestBlob = "e9c5c5ea5bbfd0cdbc595430d8e64aab69731bb5"
	checkoutBadRuleBlob = "01274fcd400711faf65bfae06406621e35be5804"
)

// checkoutGoEnv returns the environment for child processes: the caller
// environment minus every GIT_* variable, so Git discovery cannot be
// redirected to another repository by the caller.
func checkoutGoEnv() []string {
	var env []string
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		if strings.HasPrefix(strings.ToUpper(name), "GIT_") {
			continue
		}
		env = append(env, entry)
	}
	return env
}

// runGitIn runs git inside dir with repository discovery confined to dir.
func runGitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(checkoutGoEnv(),
		"GIT_CEILING_DIRECTORIES="+filepath.Dir(dir),
		"GIT_TERMINAL_PROMPT=0",
		"GIT_OPTIONAL_LOCKS=0",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// checkoutStore is a GitRuleStore whose git children run with the same
// stripped environment as the other checkout children, so an inherited
// GIT_DIR or GIT_WORK_TREE cannot redirect the loader to another repository.
type checkoutStore struct {
	inner *store.GitRuleStore
}

func (s checkoutStore) Load(ctx context.Context, ref domain.TrustedRef) (domain.RuleSet, error) {
	return s.inner.Load(ctx, ref)
}

func (s checkoutStore) VerifyEvidence(ctx context.Context, ref domain.TrustedRef, evidence []string) error {
	return s.inner.VerifyEvidence(ctx, ref, evidence)
}

// newCheckoutStore returns a GitRuleStore whose git children run with every
// GIT_* variable removed. The store builds its child environment from
// os.Environ(), so the stripping happens in a launcher that is the parent of
// the real git process and sets the stripped environment only on that child.
//
// On Windows the launcher is a copy of the go test binary itself: re-executing
// the test binary with DEVCONTEXT_GIT_LAUNCHER set makes TestMain run git with
// the stripped environment and exit with its status. On other platforms the
// launcher is a /bin/sh script.
//
// The test process environment is never modified: the store's environment
// carries no GIT_* variables, and DEVCONTEXT_GIT_LAUNCHER reaches the launcher
// only through a small wrapper executable that is the store's git executable
// and starts the launcher copy with that single variable added.
func newCheckoutStore(t *testing.T, trusted *store.TrustPolicy) domain.RuleStore {
	t.Helper()
	if runtime.GOOS != "windows" {
		script := "#!/bin/sh\nunset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE GIT_OBJECT_DIRECTORY\nunset GIT_ALTERNATE_OBJECT_DIRECTORIES GIT_COMMON_DIR GIT_CONFIG GIT_CONFIG_COUNT\nunset GIT_CONFIG_GLOBAL GIT_CONFIG_SYSTEM GIT_CONFIG_NOSYSTEM GIT_CEILING_DIRECTORIES\nexec git \"$@\"\n"
		path := filepath.Join(t.TempDir(), "git-launcher.sh")
		if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
			t.Fatalf("environment error: cannot write git launcher: %v", err)
		}
		return checkoutStore{inner: store.NewGitRuleStore(trusted, store.WithGitExecutable(path))}
	}
	return checkoutStore{inner: store.NewGitRuleStore(trusted, store.WithGitExecutable(useCheckoutLauncher(t)))}
}

// TestMain doubles as the git launcher for newCheckoutStore. When the binary
// is started as that launcher it clears GIT_* variables and execs git with the
// forwarded arguments; otherwise it runs the tests normally.
func TestMain(m *testing.M) {
	if os.Getenv("DEVCONTEXT_GIT_LAUNCHER") == "1" {
		os.Exit(runGitLauncher())
	}
	os.Exit(m.Run())
}

func runGitLauncher() int {
	gitPath, err := exec.LookPath("git")
	if err != nil {
		fmt.Fprintf(os.Stderr, "git launcher: git not found: %v\n", err)
		return 127
	}
	cmd := exec.Command(gitPath, os.Args[1:]...)
	cmd.Env = checkoutGoEnv()
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return exitErr.ExitCode()
		}
		fmt.Fprintf(os.Stderr, "git launcher: %v\n", err)
		return 127
	}
	return 0
}

// useCheckoutLauncher writes the launcher copy of the test binary and a small
// Go wrapper program that runs it with DEVCONTEXT_GIT_LAUNCHER=1. It returns
// the path of the wrapper, which becomes the store's git executable.
//
// The wrapper is the parent of the launcher: it adds the single launcher
// variable to its own child environment and forwards its arguments. The test
// process environment therefore stays exactly as the caller left it, and the
// store's environment (copied from the test process by the store) carries no
// GIT_* variables. The wrapper's working directory is the repository root
// because the store runs git with -C <root>, so the launcher is named by its
// absolute path.
func useCheckoutLauncher(t *testing.T) string {
	t.Helper()
	if os.Getenv("DEVCONTEXT_GIT_LAUNCHER") == "1" {
		t.Fatal("environment error: DEVCONTEXT_GIT_LAUNCHER=1 is set in the test process")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("environment error: cannot locate test executable: %v", err)
	}
	raw, err := os.ReadFile(exe)
	if err != nil {
		t.Fatalf("environment error: cannot read test executable: %v", err)
	}
	dir := t.TempDir()
	launcher := filepath.Join(dir, "git-launcher.exe")
	if err := os.WriteFile(launcher, raw, 0o755); err != nil {
		t.Fatalf("environment error: cannot write git launcher: %v", err)
	}
	src := filepath.Join(dir, "wrapper", "main.go")
	if err := os.MkdirAll(filepath.Dir(src), 0o755); err != nil {
		t.Fatalf("environment error: cannot create wrapper source dir: %v", err)
	}
	program := "package main\n\n" +
		"import (\n\t\"os\"\n\t\"os/exec\"\n)\n\n" +
		"func main() {\n" +
		"\tcmd := exec.Command(" + strconv.Quote(launcher) + ", os.Args[1:]...)\n" +
		"\tcmd.Env = append(os.Environ(), \"DEVCONTEXT_GIT_LAUNCHER=1\")\n" +
		"\tcmd.Stdin = os.Stdin\n" +
		"\tcmd.Stdout = os.Stdout\n" +
		"\tcmd.Stderr = os.Stderr\n" +
		"\tif err := cmd.Run(); err != nil {\n" +
		"\t\tif exitErr, ok := err.(*exec.ExitError); ok {\n" +
		"\t\t\tos.Exit(exitErr.ExitCode())\n" +
		"\t\t}\n" +
		"\t\tos.Exit(127)\n" +
		"\t}\n" +
		"}\n"
	if err := os.WriteFile(src, []byte(program), 0o644); err != nil {
		t.Fatalf("environment error: cannot write wrapper source: %v", err)
	}
	wrapper := filepath.Join(dir, "git-wrapper.exe")
	build := exec.Command("go", "build", "-o", wrapper, src)
	build.Env = checkoutGoEnv()
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("environment error: cannot build git launcher wrapper: %v\n%s", err, out)
	}
	return wrapper
}

// runGo runs the go tool with cwd as working directory and returns stdout,
// stderr and the process exit code. An error that is not an exit status
// (for example go missing from PATH) fails the test as an environment error.
func runGo(t *testing.T, cwd string, args ...string) (string, string, int) {
	t.Helper()
	cmd := exec.Command("go", args...)
	cmd.Dir = cwd
	cmd.Env = checkoutGoEnv()
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err == nil {
		return stdout.String(), stderr.String(), 0
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("environment error running go %v in %s: %v", args, cwd, err)
	}
	return stdout.String(), stderr.String(), exitErr.ExitCode()
}

// generateCheckoutRepo runs the shipped generate.ps1 into a fresh empty
// directory and returns the generated repository root and the two SHAs it
// printed.
func generateCheckoutRepo(t *testing.T) (string, string, string) {
	t.Helper()
	script, err := filepath.Abs(checkoutGenerator)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(script); err != nil {
		t.Fatalf("generator missing: %v", err)
	}
	root := filepath.Join(t.TempDir(), "checkout-sample")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.Command("powershell", "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", script, "-Target", root)
	} else {
		cmd = exec.Command("pwsh", "-NoProfile", "-File", script, "-Target", root)
	}
	cmd.Dir = filepath.Dir(filepath.Dir(script))
	cmd.Env = checkoutGoEnv()
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("generate.ps1 failed: %v\n%s", err, out)
	}
	bad := shaFromOutput(t, string(out), "BadCommit")
	fixed := shaFromOutput(t, string(out), "FixedCommit")
	return root, bad, fixed
}

// shaFromOutput reads "Name : <sha>" from generate.ps1 output.
func shaFromOutput(t *testing.T, output, name string) string {
	t.Helper()
	for _, line := range strings.Split(output, "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), ":")
		if ok && strings.TrimSpace(key) == name {
			return strings.TrimSpace(value)
		}
	}
	t.Fatalf("generate.ps1 output has no %s line:\n%s", name, output)
	return ""
}

// checkoutExpectation is one row of the independent rule truth table.
type checkoutExpectation struct {
	id     string
	truth  domain.Truth
	action domain.Action
}

// checkoutExpectations is the authored truth table on payment_valid.
var checkoutExpectations = []checkoutExpectation{
	{"payment.retry", domain.True, domain.Apply},
	{"payment.lock_timeout", domain.False, domain.Abstain},
	{"payment.schema_migration", domain.False, domain.Abstain},
	{"payment.currency_rounding", domain.False, domain.Abstain},
	{"payment.webhook_signature", domain.False, domain.Abstain},
}

// badSuitePass and fixedSuitePass are the complete list of tests that must
// report === RUN and --- PASS for each version of the sample.
var badSuitePass = []string{
	"=== RUN   TestChargeDoesNotRetryNonRetryableError",
	"--- PASS: TestChargeDoesNotRetryNonRetryableError",
	"=== RUN   TestChargeRejectsUnsafePayment",
	"--- PASS: TestChargeRejectsUnsafePayment",
	"=== RUN   TestChargeRejectsInvalidRequest",
	"--- PASS: TestChargeRejectsInvalidRequest",
	"=== RUN   TestChargeSucceedsWithoutContention",
	"--- PASS: TestChargeSucceedsWithoutContention",
	"=== RUN   ExampleCharge",
	"--- PASS: ExampleCharge",
}

var fixedSuitePass = append([]string{
	"=== RUN   TestChargeRetriesLockContention",
	"--- PASS: TestChargeRetriesLockContention",
}, badSuitePass...)

// TestCheckoutGeneratedCommitsAcceptance generates two independent
// repositories with the shipped generate.ps1, runs the same fixed test file
// at the bad and fixed SHA of each, and loads .devcontext/rules.json from all
// four real commits through the real GitRuleStore.
func TestCheckoutGeneratedCommitsAcceptance(t *testing.T) {
	fields := loadPaymentFields(t)
	snap := snapshotFromFields(fields)
	for _, run := range []string{"genA", "genB"} {
		t.Run(run, func(t *testing.T) {
			repo, bad, fixed := generateCheckoutRepo(t)
			if bad != checkoutBadSHA || fixed != checkoutFixedSHA {
				t.Fatalf("generated SHAs = %s / %s, want %s / %s", bad, fixed, checkoutBadSHA, checkoutFixedSHA)
			}

			// Both commits carry byte-identical fixed tests and rules.
			if got := runGitIn(t, repo, "rev-parse", bad+":service/payment/charge_test.go"); got != checkoutBadTestBlob {
				t.Fatalf("bad test blob = %s, want %s", got, checkoutBadTestBlob)
			}
			if got := runGitIn(t, repo, "rev-parse", bad+":.devcontext/rules.json"); got != checkoutBadRuleBlob {
				t.Fatalf("bad rules blob = %s, want %s", got, checkoutBadRuleBlob)
			}
			for _, rel := range []string{"service/payment/charge_test.go", ".devcontext/rules.json"} {
				if runGitIn(t, repo, "rev-parse", fixed+":"+rel) != runGitIn(t, repo, "rev-parse", bad+":"+rel) {
					t.Fatalf("%s differs between bad and fixed commits", rel)
				}
			}
			// The only difference between the two generated commits is the
			// charge implementation; tests, rules and every other file are
			// identical.
			if got := runGitIn(t, repo, "diff", "--name-only", bad, fixed); got != "service/payment/charge.go" {
				t.Fatalf("git diff --name-only %s %s = %q, want %q", bad, fixed, got, "service/payment/charge.go")
			}

			verifyCheckoutSuites(t, repo, bad, fixed)

			// Load .devcontext/rules.json from each of the two real commits
			// through the real GitRuleStore, while the working tree stays on
			// the fixed commit.
			for _, commit := range []string{bad, fixed} {
				t.Run("rules@"+commit[:7], func(t *testing.T) {
					verifyCommitRules(t, repo, commit, snap)
				})
			}

			// The lexically similar lock_timeout rule only applies to the
			// sqlite-backed unit-test job, never to the target snapshot.
			t.Run("lock_timeout_other_context", func(t *testing.T) {
				other := make(map[string]string, len(fields))
				for k, v := range fields {
					other[k] = v
				}
				other["ci.job"], other["runtime.db_engine"] = "unit-test", "sqlite"
				verifyCommitRules(t, repo, fixed, snapshotFromFields(other), checkoutExpectation{
					"payment.lock_timeout", domain.True, domain.Apply,
				})
			})
		})
	}
}

// verifyCheckoutSuites checks out each SHA in repo and runs the same full
// suite. The bad commit must exit 1 with CHECKOUT_LOCK_CONTENTION as its only
// failure; the fixed commit must exit 0 with every test passing.
func verifyCheckoutSuites(t *testing.T, repo, bad, fixed string) {
	t.Helper()
	runGitIn(t, repo, "checkout", "--quiet", bad)
	if got := runGitIn(t, repo, "rev-parse", "HEAD"); got != bad {
		t.Fatalf("checked out %s, want %s", got, bad)
	}
	stdout, stderr, code := runGo(t, repo, "test", "-count=1", "-v", "./...")
	if code != 1 {
		t.Fatalf("bad suite exit = %d, want 1\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}
	for _, marker := range []string{"no tests to run", "[build failed]", "[setup failed]", "build constraints exclude"} {
		if strings.Contains(stdout+stderr, marker) {
			t.Fatalf("bad suite did not run the tests (%s):\n%s\n%s", marker, stdout, stderr)
		}
	}
	badWant := append([]string{
		"=== RUN   TestChargeRetriesLockContention",
		"--- FAIL: TestChargeRetriesLockContention",
		"CHECKOUT_LOCK_CONTENTION",
	}, badSuitePass...)
	for _, want := range badWant {
		if !strings.Contains(stdout, want) {
			t.Fatalf("bad suite output missing %q:\n%s", want, stdout)
		}
	}
	if strings.Count(stdout, "--- FAIL:") != 1 {
		t.Fatalf("bad suite must have exactly one failing test:\n%s", stdout)
	}

	runGitIn(t, repo, "checkout", "--quiet", fixed)
	if got := runGitIn(t, repo, "rev-parse", "HEAD"); got != fixed {
		t.Fatalf("checked out %s, want %s", got, fixed)
	}
	stdout, stderr, code = runGo(t, repo, "test", "-count=1", "-v", "./...")
	if code != 0 {
		t.Fatalf("fixed suite exit = %d, want 0\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}
	for _, want := range fixedSuitePass {
		if !strings.Contains(stdout, want) {
			t.Fatalf("fixed suite output missing %q:\n%s", want, stdout)
		}
	}
	if strings.Contains(stdout, "--- FAIL:") {
		t.Fatalf("fixed suite reported a failure:\n%s", stdout)
	}
}

// verifyCommitRules pins one real generated commit in a local trust policy
// outside the repository, loads .devcontext/rules.json from the Git object
// tree and checks the independent rule expectations. extra lists additional
// rows evaluated on the same snapshot besides checkoutExpectations.
func verifyCommitRules(t *testing.T, repo, commit string, snap domain.Snapshot, extra ...checkoutExpectation) {
	t.Helper()
	trustPath := writeTrustPolicy(t, repo, commit)
	trusted, err := store.LoadTrustPolicy(trustPath)
	if err != nil {
		t.Fatalf("LoadTrustPolicy: %v", err)
	}
	ref, ok := trusted.Ref("checkout")
	if !ok {
		t.Fatal("trust policy has no checkout ref")
	}
	set, err := newCheckoutStore(t, trusted).Load(context.Background(), ref)
	if err != nil {
		t.Fatalf("GitRuleStore.Load(%s): %v", commit, err)
	}
	if set.Ref.Commit != commit {
		t.Fatalf("ruleset ref commit = %s, want %s", set.Ref.Commit, commit)
	}
	var ids []string
	for _, rule := range set.Rules {
		ids = append(ids, rule.ID)
	}
	if !slices.Equal(ids, expectedRuleIDs) {
		t.Fatalf("rule ids = %v, want %v", ids, expectedRuleIDs)
	}
	rows := checkoutExpectations
	if len(extra) > 0 {
		rows = extra
	}
	for _, tc := range rows {
		rule := findRule(t, set, tc.id)
		got := matcher.Match(rule, snap)
		if got.Truth != tc.truth || policy.MaxAction(got.Truth, len(got.Missing) > 0) != tc.action {
			t.Fatalf("%s@%s: got %+v, want truth=%v action=%v", tc.id, commit[:7], got, tc.truth, tc.action)
		}
	}
}

// TestCheckoutRuleManifest pins the manifest shape and the trusted loader.
func TestCheckoutRuleManifest(t *testing.T) {
	set, _ := loadTrustedRules(t, "charge_fixed.go.txt")

	var ids []string
	for _, rule := range set.Rules {
		ids = append(ids, rule.ID)
	}
	if !slices.Equal(ids, expectedRuleIDs) {
		t.Fatalf("rule ids = %v, want %v", ids, expectedRuleIDs)
	}
	if len(set.Rules) != 5 {
		t.Fatalf("rule count = %d, want 5 (payment.retry plus 4 distractors)", len(set.Rules))
	}
	if set.Digest == "" || !strings.HasPrefix(set.Digest, "sha256:") {
		t.Fatalf("ruleset digest = %q, want sha256 prefix", set.Digest)
	}
	for _, rule := range set.Rules {
		if rule.Digest == "" || !strings.HasPrefix(rule.Digest, "sha256:") {
			t.Fatalf("rule %q digest = %q", rule.ID, rule.Digest)
		}
		if len(rule.Evidence) == 0 {
			t.Fatalf("rule %q has no evidence", rule.ID)
		}
	}
	payment := findRule(t, set, "payment.retry")
	if payment.Suite != "payment_valid" || payment.Revision != 3 {
		t.Fatalf("payment.retry = %+v, want suite payment_valid revision 3", payment)
	}
	if len(payment.WatchPaths) != 2 || payment.WatchPaths[0] != "service/payment/charge.go" {
		t.Fatalf("payment.retry watch_paths = %v", payment.WatchPaths)
	}
}

// TestCheckoutRuleExpectations asserts the independent truth table on the
// payment_valid snapshot: payment.retry applies, the four distractors do not,
// and the lexically similar lock_timeout rule is explicitly inapplicable.
func TestCheckoutRuleExpectations(t *testing.T) {
	set, _ := loadTrustedRules(t, "charge_fixed.go.txt")
	fields := loadPaymentFields(t)
	snap := snapshotFromFields(fields)

	cases := []struct {
		id     string
		truth  domain.Truth
		action domain.Action
	}{
		{"payment.retry", domain.True, domain.Apply},
		{"payment.lock_timeout", domain.False, domain.Abstain},
		{"payment.schema_migration", domain.False, domain.Abstain},
		{"payment.currency_rounding", domain.False, domain.Abstain},
		{"payment.webhook_signature", domain.False, domain.Abstain},
	}
	for _, tc := range cases {
		t.Run(tc.id, func(t *testing.T) {
			rule := findRule(t, set, tc.id)
			got := matcher.Match(rule, snap)
			if got.Truth != tc.truth || policy.MaxAction(got.Truth, len(got.Missing) > 0) != tc.action {
				t.Fatalf("%s: got %+v, want truth=%v action=%v", tc.id, got, tc.truth, tc.action)
			}
		})
	}

	// payment.lock_timeout is lexically close to payment.retry but only
	// applies to the sqlite-backed unit-test job. Prove it matches there and
	// not on the target snapshot.
	lockTimeout := findRule(t, set, "payment.lock_timeout")
	target := matcher.Match(lockTimeout, snap)
	if target.Truth != domain.False {
		t.Fatalf("payment.lock_timeout must not apply to the integration-test target: %+v", target)
	}
	other := map[string]string{}
	for k, v := range fields {
		other[k] = v
	}
	other["ci.job"], other["runtime.db_engine"] = "unit-test", "sqlite"
	if got := matcher.Match(lockTimeout, snapshotFromFields(other)); got.Truth != domain.True {
		t.Fatalf("payment.lock_timeout must apply to unit-test + sqlite: %+v", got)
	}
}

// TestCheckoutC48Abstains keeps C48 unchanged and confirms the payment rule
// abstains when the current runtime database is mysql.
func TestCheckoutC48Abstains(t *testing.T) {
	raw, err := os.ReadFile(c48File)
	if err != nil {
		t.Fatalf("read C48: %v", err)
	}
	sum := sha256.Sum256(raw)
	if hex.EncodeToString(sum[:]) != c48SHA256 {
		t.Fatalf("C48.jsonl changed: sha256=%s", hex.EncodeToString(sum[:]))
	}
	var c domain.Case
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatalf("decode C48: %v", err)
	}
	set, _ := loadTrustedRules(t, "charge_fixed.go.txt")
	fields := loadPaymentFields(t)
	for key, value := range c.Given {
		fields[key] = value
	}
	got := matcher.Match(findRule(t, set, "payment.retry"), snapshotFromFields(fields))
	if got.Truth != domain.False || policy.MaxAction(got.Truth, len(got.Missing) > 0) != c.ExpectedAction {
		t.Fatalf("C48 must abstain, got %+v want %v", got, c.ExpectedAction)
	}
}
