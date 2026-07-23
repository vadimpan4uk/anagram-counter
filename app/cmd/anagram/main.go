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
		os.Exit(exitUsage)
	}

	// Soft memory limit: makes the GC work harder to stay under the target. It
	// bounds transient/overhead memory, not the live O(distinct words) set — see
	// -count-only for that. Set before any significant allocation.
	if opts.MemLimitMB > 0 {
		debug.SetMemoryLimit(int64(opts.MemLimitMB) * bytesPerMiB)
	}

	ctx, cancel := context.WithCancel(context.Background())

	// Buffer both stages of the two-stage interrupt so a fast second Ctrl-C
	// is never dropped before the handler reads the first.
	sigCh := make(chan os.Signal, signalChannelBuffer)
	signal.Notify(sigCh, os.Interrupt)
	go func() {
		<-sigCh
		fmt.Fprintln(os.Stderr, "\ninterrupt received: finishing partial report (Ctrl-C again to abort)...")
		cancel()
		<-sigCh
		fmt.Fprintln(os.Stderr, "\nsecond interrupt: aborting immediately")
		os.Exit(exitInterrupted)
	}()

	code := run(ctx, opts, os.Stdout, os.Stderr)
	cancel()
	os.Exit(code)
}
