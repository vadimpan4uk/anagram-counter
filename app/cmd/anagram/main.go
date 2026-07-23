// Command anagram counts anagram groups across all text files in a directory.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"runtime/debug"
)

func main() {
	opts, err := parseArgs(os.Args[1:])
	if err != nil {
		fmt.Fprintf(os.Stderr, "usage error: %v\n", err)
		fmt.Fprintln(os.Stderr, "usage: anagram [flags] <dir>")
		os.Exit(2)
	}

	// Soft memory limit: makes the GC work harder to stay under the target. It
	// bounds transient/overhead memory, not the live O(distinct words) set — see
	// -count-only for that. Set before any significant allocation.
	if opts.MemLimitMB > 0 {
		debug.SetMemoryLimit(int64(opts.MemLimitMB) << 20)
	}

	ctx, cancel := context.WithCancel(context.Background())

	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, os.Interrupt)
	go func() {
		<-sigCh
		fmt.Fprintln(os.Stderr, "\ninterrupt received: finishing partial report (Ctrl-C again to abort)...")
		cancel()
		<-sigCh
		fmt.Fprintln(os.Stderr, "\nsecond interrupt: aborting immediately")
		os.Exit(130)
	}()

	code := run(ctx, opts, os.Stdout, os.Stderr)
	cancel()
	os.Exit(code)
}
