package main

import (
	"context"
	"fmt"
	"io"
	"os"
)

func run(args []string, in io.Reader, out io.Writer) error {
	return execute(context.Background(), args, in, out)
}

func main() {
	if err := run(os.Args[1:], os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
