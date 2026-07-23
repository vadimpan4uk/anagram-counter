// Package pipeline discovers files and runs the concurrent anagram scan.
package pipeline

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"sync"

	"github.com/vadimpan4uk/anagram-counter/internal/aggregate"
	"github.com/vadimpan4uk/anagram-counter/internal/progress"
	"github.com/vadimpan4uk/anagram-counter/internal/tokenize"
)

// maxErrorSamples bounds BOTH the per-worker sample slice and the merged total.
const maxErrorSamples = 10

// OpenFunc opens a file for reading; injectable for testing.
type OpenFunc func(path string) (io.ReadCloser, error)

func osOpen(path string) (io.ReadCloser, error) { return os.Open(path) }

// Config configures a pipeline run.
type Config struct {
	Workers int
	OutPath string // absolute; excluded during discovery by the caller
	Open    OpenFunc
}

// ErrorSample records one file-level failure for the summary.
type ErrorSample struct {
	Path string
	Err  error
}

// Result is the merged output of a run.
type Result struct {
	Groups       map[string]*aggregate.Group
	ErrorSamples []ErrorSample
}

// Discover returns absolute paths of regular files directly in dir, excluding
// outAbsPath. Subdirectories, symlinks, and irregular files are skipped and
// counted. Directory-read failure is returned as an error (preflight concern).
func Discover(dir, outAbsPath string) ([]string, int, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, 0, err
	}
	var jobs []string
	skipped := 0
	for _, e := range entries {
		info, err := e.Info() // lstat semantics: does not follow symlinks
		if err != nil || !info.Mode().IsRegular() {
			skipped++
			continue
		}
		abs, err := filepath.Abs(filepath.Join(dir, e.Name()))
		if err != nil {
			skipped++
			continue
		}
		if abs == outAbsPath {
			continue // excluded input, not a skip
		}
		jobs = append(jobs, abs)
	}
	return jobs, skipped, nil
}

// Run scans jobs with a bounded worker pool and returns the merged result.
func Run(ctx context.Context, cfg Config, jobs []string, c *progress.Counters) *Result {
	c.FilesTotal.Store(int64(len(jobs)))
	open := cfg.Open
	if open == nil {
		open = osOpen
	}
	workers := cfg.Workers
	if workers < 1 {
		workers = 1
	}

	aggs := make([]*aggregate.Aggregator, workers)
	samples := make([][]ErrorSample, workers)
	for i := range aggs {
		aggs[i] = aggregate.New()
	}

	jobCh := make(chan string)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			for path := range jobCh {
				processFile(ctx, path, open, aggs[idx], c, idx, &samples[idx])
			}
		}(i)
	}

feed:
	for _, p := range jobs {
		select {
		case <-ctx.Done():
			break feed
		case jobCh <- p:
		}
	}
	close(jobCh)
	wg.Wait()

	merged := aggregate.MergeAll(aggs)
	var collected []ErrorSample
	for _, s := range samples {
		collected = append(collected, s...)
	}
	if len(collected) > maxErrorSamples {
		collected = collected[:maxErrorSamples]
	}
	return &Result{Groups: merged.Groups(), ErrorSamples: collected}
}

func processFile(ctx context.Context, path string, open OpenFunc, agg *aggregate.Aggregator, c *progress.Counters, idx int, samples *[]ErrorSample) {
	rc, err := open(path)
	if err != nil {
		c.Errors.Add(1)
		appendSample(samples, path, err)
		return
	}
	defer rc.Close()

	tk := tokenize.New(rc)
	n := 0
	for {
		if n%1024 == 0 && ctx.Err() != nil {
			return // cancelled; words already added remain in the partial result
		}
		w, ok := tk.Next()
		if !ok {
			break
		}
		if agg.Add(w) {
			// A new group appeared: republish immediately so the reporter's
			// summed size stays a true upper bound (never lags below reality).
			c.SetGroupSize(idx, agg.Len())
		}
		c.Words.Add(1)
		n++
	}
	c.SetGroupSize(idx, agg.Len())
	if err := tk.Err(); err != nil {
		c.Errors.Add(1)
		appendSample(samples, path, err)
		return // read error => not counted as fully processed
	}
	c.FilesDone.Add(1) // only on clean EOF
}

func appendSample(s *[]ErrorSample, path string, err error) {
	if len(*s) < maxErrorSamples {
		*s = append(*s, ErrorSample{Path: path, Err: err})
	}
}
