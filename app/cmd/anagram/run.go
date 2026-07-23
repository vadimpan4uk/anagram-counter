package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/vadimpan4uk/anagram-counter/internal/pipeline"
	"github.com/vadimpan4uk/anagram-counter/internal/progress"
	"github.com/vadimpan4uk/anagram-counter/internal/report"
)

// Process exit codes.
const (
	exitOK          = 0
	exitError       = 1   // preflight failure or -out write failure
	exitUsage       = 2   // CLI usage/validation error
	exitInterrupted = 130 // interrupted by SIGINT (128 + signal number)
)

const bytesPerMiB = 1 << 20

// signalChannelBuffer holds both stages of the two-stage SIGINT handler.
const signalChannelBuffer = 2

// Flag defaults (the -workers default is runtime.NumCPU(), not a constant).
const (
	defaultTop        = 20
	defaultOutPath    = "anagram-groups.txt"
	defaultProgress   = 2 * time.Second
	defaultMinMembers = 1
	defaultChunkMB    = 32
	defaultMemLimitMB = 0
)

// Options holds validated CLI configuration.
type Options struct {
	Dir        string
	OutPath    string
	Workers    int
	Top        int
	MinMembers int
	Progress   time.Duration
	ChunkMB    int  // split files larger than this (MiB) into parallel chunks; 0 disables
	CountOnly  bool // retain only counts, not member spellings (bounds memory)
	MemLimitMB int  // soft runtime memory limit (MiB) via debug.SetMemoryLimit; 0 disables
}

// parseArgs parses and validates args (excluding the program name).
func parseArgs(args []string) (Options, error) {
	fs := flag.NewFlagSet("anagram", flag.ContinueOnError)
	fs.SetOutput(io.Discard) // main.go already prints a clean usage error
	workers := fs.Int("workers", runtime.NumCPU(), "worker pool size")
	top := fs.Int("top", defaultTop, "number of largest groups printed to stdout")
	out := fs.String("out", defaultOutPath, "path for the full TSV result")
	prog := fs.Duration("progress", defaultProgress, "progress reporting interval")
	minMembers := fs.Int("min-members", defaultMinMembers, "report only groups with >= this many distinct members")
	chunkMB := fs.Int("chunk-mb", defaultChunkMB, "split files larger than this many MiB into parallel chunks (0 disables)")
	countOnly := fs.Bool("count-only", false, "retain only per-group counts, not member spellings (bounds memory to O(groups))")
	memLimitMB := fs.Int("mem-limit-mb", defaultMemLimitMB, "soft runtime memory limit in MiB via GOMEMLIMIT/SetMemoryLimit (0 disables)")
	if err := fs.Parse(args); err != nil {
		return Options{}, err
	}
	if fs.NArg() != 1 {
		return Options{}, fmt.Errorf("expected exactly one directory argument, got %d", fs.NArg())
	}
	if *workers < 1 {
		return Options{}, errors.New("-workers must be > 0")
	}
	if *prog <= 0 {
		return Options{}, errors.New("-progress must be > 0")
	}
	if *top < 0 {
		return Options{}, errors.New("-top must be >= 0")
	}
	if *minMembers < 1 {
		return Options{}, errors.New("-min-members must be >= 1")
	}
	if *chunkMB < 0 {
		return Options{}, errors.New("-chunk-mb must be >= 0")
	}
	if *memLimitMB < 0 {
		return Options{}, errors.New("-mem-limit-mb must be >= 0")
	}
	if *countOnly && *minMembers > 1 {
		return Options{}, errors.New("-count-only cannot use -min-members > 1 (no member data is retained)")
	}
	outAbs, err := filepath.Abs(*out)
	if err != nil {
		return Options{}, fmt.Errorf("resolving -out path: %w", err)
	}
	return Options{
		Dir:        fs.Arg(0),
		OutPath:    outAbs,
		Workers:    *workers,
		Top:        *top,
		MinMembers: *minMembers,
		Progress:   *prog,
		ChunkMB:    *chunkMB,
		CountOnly:  *countOnly,
		MemLimitMB: *memLimitMB,
	}, nil
}

// run orchestrates the full pipeline and returns a process exit code.
func run(ctx context.Context, opts Options, stdout, stderr io.Writer) int {
	start := time.Now()

	info, err := os.Stat(opts.Dir)
	if err != nil {
		fmt.Fprintf(stderr, "error: cannot access %q: %v\n", opts.Dir, err)
		return exitError
	}
	if !info.IsDir() {
		fmt.Fprintf(stderr, "error: %q is not a directory\n", opts.Dir)
		return exitError
	}

	jobs, skipped, err := pipeline.Discover(opts.Dir, opts.OutPath)
	if err != nil {
		fmt.Fprintf(stderr, "error: reading directory: %v\n", err)
		return exitError
	}

	counters := progress.NewCounters(opts.Workers)
	reporter := progress.NewReporter(counters, opts.Progress, start, stderr)
	repCtx, stopReporter := context.WithCancel(ctx)
	repDone := make(chan struct{})
	go func() { reporter.Run(repCtx); close(repDone) }()

	res := pipeline.Run(ctx, pipeline.Config{
		Workers:   opts.Workers,
		OutPath:   opts.OutPath,
		ChunkSize: int64(opts.ChunkMB) * bytesPerMiB,
		CountOnly: opts.CountOnly,
	}, jobs, counters)

	stopReporter()
	<-repDone
	counters.SampleHeap() // capture peak across merge

	ranked := report.Rank(res.Groups, opts.MinMembers)
	counters.SampleHeap() // Rank materializes []Result + member slices — likely the true peak

	report.PrintTop(stdout, ranked, opts.Top)

	exit := exitOK
	if err := writeOut(opts.OutPath, ranked); err != nil {
		fmt.Fprintf(stderr, "error: writing -out %q: %v\n", opts.OutPath, err)
		exit = exitError
	}
	counters.SampleHeap() // account for any allocation during the full-result write

	printSummary(stdout, summary{
		identified: len(res.Groups),
		reported:   len(ranked),
		words:      counters.Words.Load(),
		filesDone:  counters.FilesDone.Load(),
		filesTotal: counters.FilesTotal.Load(),
		skipped:    skipped,
		errors:     counters.Errors.Load(),
		samples:    res.ErrorSamples,
		peakHeap:   counters.PeakHeap.Load(),
		elapsed:    time.Since(start),
	})

	// SIGINT/cancellation takes precedence over an -out write failure.
	if ctx.Err() != nil {
		return exitInterrupted
	}
	return exit
}

func writeOut(path string, ranked []report.Result) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	if err := report.WriteTSV(f, ranked); err != nil {
		return errors.Join(err, f.Close())
	}
	return f.Close()
}

type summary struct {
	identified, reported         int
	words, filesDone, filesTotal int64
	skipped                      int
	errors                       int64
	samples                      []pipeline.ErrorSample
	peakHeap                     uint64
	elapsed                      time.Duration
}

func printSummary(w io.Writer, s summary) {
	fmt.Fprintln(w, "\n--- summary ---")
	fmt.Fprintf(w, "groups identified : %d\n", s.identified)
	fmt.Fprintf(w, "groups reported   : %d\n", s.reported)
	fmt.Fprintf(w, "words scanned     : %d\n", s.words)
	fmt.Fprintf(w, "files processed   : %d/%d (skipped %d)\n", s.filesDone, s.filesTotal, s.skipped)
	fmt.Fprintf(w, "errors            : %d\n", s.errors)
	for _, es := range s.samples {
		fmt.Fprintf(w, "  - %s: %v\n", es.Path, es.Err)
	}
	fmt.Fprintf(w, "peak heap         : %.2f MiB\n", float64(s.peakHeap)/bytesPerMiB)
	fmt.Fprintf(w, "execution time    : %s\n", s.elapsed.Round(time.Millisecond))
}
