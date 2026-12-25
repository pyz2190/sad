package providers

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/pyz2190/sad/internal/store"
)

const providerHelperEnv = "DEVCONTEXT_PROVIDERS_TEST_HELPER"

// TestHelperProcess is re-executed as a separate short-lived process by the
// restart test. It is a no-op during ordinary go test runs.
func TestHelperProcess(t *testing.T) {
	if os.Getenv(providerHelperEnv) != "1" {
		return
	}
	if err := runProviderHelper(); err != nil {
		fmt.Fprintln(os.Stderr, "providers helper:", err)
		os.Exit(1)
	}
	os.Exit(0)
}

func runProviderHelper() error {
	ctx := context.Background()
	st, err := store.Open(ctx, os.Getenv("DEVCONTEXT_PROVIDERS_DB"))
	if err != nil {
		return err
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		return err
	}
	collector := &Collector{
		Store: st,
		CI:    &CIProvider{File: os.Getenv("DEVCONTEXT_PROVIDERS_CI")},
		Workspace: &WorkspaceProvider{
			File: os.Getenv("DEVCONTEXT_PROVIDERS_WORKSPACE"),
		},
		Proof: &ProofProvider{
			Root:       os.Getenv("DEVCONTEXT_PROVIDERS_ROOT"),
			File:       os.Getenv("DEVCONTEXT_PROVIDERS_PROOF"),
			WatchPaths: []string{"service/payment/charge.go", "go.mod"},
		},
	}
	_, err = collector.Collect(ctx, os.Getenv("DEVCONTEXT_PROVIDERS_RUN"), providerScope())
	return err
}

func runProviderHelperProcess(t *testing.T, env map[string]string) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperProcess$")
	cmd.Env = append(os.Environ(), providerHelperEnv+"=1")
	for key, value := range env {
		cmd.Env = append(cmd.Env, key+"="+value)
	}
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("providers helper: %v\n%s", err, output)
	}
}

func TestCollectorPersistsAcrossRealProcesses(t *testing.T) {
	ctx := context.Background()
	root, ciPath, workspacePath, proofPath, _, digest := providerFixture(t)
	writeJSONFile(t, ciPath, baseCI())
	writeJSONFile(t, workspacePath, baseWorkspace())
	writeJSONFile(t, proofPath, baseProof(digest))
	dbPath := filepath.Join(t.TempDir(), "state.db")
	st := openProviderStore(t, dbPath)
	reader := &Collector{Store: st}
	env := map[string]string{
		"DEVCONTEXT_PROVIDERS_DB":        dbPath,
		"DEVCONTEXT_PROVIDERS_ROOT":      root,
		"DEVCONTEXT_PROVIDERS_CI":        ciPath,
		"DEVCONTEXT_PROVIDERS_WORKSPACE": workspacePath,
		"DEVCONTEXT_PROVIDERS_PROOF":     proofPath,
		"DEVCONTEXT_PROVIDERS_RUN":       "run-process",
	}

	runProviderHelperProcess(t, env)
	facts, err := reader.Load(ctx, "run-process")
	if err != nil {
		t.Fatal(err)
	}
	if mustFact(t, facts, "db.engine").Value != "postgres" ||
		mustFact(t, facts, "runtime.db_engine").Value != "postgres" ||
		mustFact(t, facts, "retry_safe").Value != "true" {
		t.Fatalf("facts after first process = %+v", facts)
	}

	workspace := baseWorkspace()
	workspace.RuntimeDBEngine = "mysql"
	workspace.Sequence = 8
	writeJSONFile(t, workspacePath, workspace)
	writeTextFile(t, filepath.Join(root, "service", "payment", "charge.go"), "package payment\n// modified\n")
	runProviderHelperProcess(t, env)
	facts, err = reader.Load(ctx, "run-process")
	if err != nil {
		t.Fatal(err)
	}
	if mustFact(t, facts, "db.engine").Value != "postgres" ||
		mustFact(t, facts, "runtime.db_engine").Value != "mysql" {
		t.Fatalf("facts after restart/switch = %+v", facts)
	}
	if mustFact(t, facts, "retry_safe").Value == "true" {
		t.Fatalf("stale proof survived file change: %+v", mustFact(t, facts, "retry_safe"))
	}

	// A separate old process submits the previous workspace sequence.
	workspace.RuntimeDBEngine = "postgres"
	workspace.Sequence = 6
	writeJSONFile(t, workspacePath, workspace)
	runProviderHelperProcess(t, env)
	facts, err = reader.Load(ctx, "run-process")
	if err != nil {
		t.Fatal(err)
	}
	if mustFact(t, facts, "runtime.db_engine").Value != "mysql" ||
		mustFact(t, facts, "db.engine").Value != "postgres" {
		t.Fatalf("old sequence resurrected a value: %+v", facts)
	}
}
