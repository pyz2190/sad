package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/pyz2190/sad/internal/domain"
	"github.com/pyz2190/sad/internal/evaluation"
)

func check(ctx context.Context, args []string, out, diagnostics io.Writer) error {
	f := flag.NewFlagSet("check", flag.ContinueOnError)
	f.SetOutput(diagnostics)
	base := f.String("base", "", "full base commit")
	head := f.String("head", "", "full candidate commit")
	repo := f.String("repo", "checkout", "repository identity")
	color := f.Bool("color", false, "highlight hint edits")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 || *base == "" || *head == "" {
		return errors.New("usage: devcontext check --base <sha> --head <sha> [--repo <id>] [--color]")
	}
	checker := evaluation.Checker{Root: ".", Approval: os.Getenv("DEVCONTEXT_REVIEW_BINDING"), L2Binding: os.Getenv("DEVCONTEXT_L2_BINDING")}
	result, err := checker.Compare(ctx, domain.Revision{RepoID: *repo, BaseCommit: *base, HeadCommit: *head}, domain.Suite{})
	if e := json.NewEncoder(out).Encode(result); e != nil {
		return e
	}
	if err != nil {
		return err
	}
	fmt.Fprint(diagnostics, evaluation.HintDiff(result.Changes, *color))
	if !result.Passed() {
		return fmt.Errorf("blocked: L1=%s L2=%s binding=%s", result.L1, result.L2, result.Binding)
	}
	return nil
}
