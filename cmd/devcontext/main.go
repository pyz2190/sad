package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"runtime"
	"runtime/debug"
	"time"
)

func run(args []string, in io.Reader, out io.Writer) error {
	return execute(context.Background(), args, in, out)
}

func main() {
	// All protocol timestamps carry an explicit offset. Use UTC for the CLI,
	// including timestamp decoding, without loading Windows time zone data.
	time.Local = time.UTC
	if runtime.GOOS == "windows" && len(os.Args) > 1 && (os.Args[1] == "prepare" || os.Args[1] == "query") {
		// A single local request has very little parallel work. Keep a
		// short-lived process from scheduling a full-machine GC mid-request.
		// Respect operator overrides and the runtime's memory limit.
		if _, ok := os.LookupEnv("GOMAXPROCS"); !ok && runtime.GOMAXPROCS(0) > 2 {
			runtime.GOMAXPROCS(2)
		}
		if _, ok := os.LookupEnv("GOGC"); !ok {
			debug.SetGCPercent(300)
		}
	}
	if err := run(os.Args[1:], os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
