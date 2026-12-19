package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/pyz2190/sad/internal/app"
)

func run(args []string, in io.Reader, out io.Writer) error {
	if len(args) != 2 || args[0] != "prepare" || args[1] != "--json" {
		return errors.New("usage: devcontext prepare --json")
	}
	req, err := app.DecodeRequest(in)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(app.Prepare(req))
}

func main() {
	if err := run(os.Args[1:], os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
