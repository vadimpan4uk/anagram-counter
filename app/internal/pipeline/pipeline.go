// Package pipeline discovers files and runs the concurrent anagram scan.
package pipeline

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"

	"github.com/vadimpan4uk/anagram-counter/internal/aggregate"
	"github.com/vadimpan4uk/anagram-counter/internal/progress"
	"github.com/vadimpan4uk/anagram-counter/internal/tokenize"
)

// maxErrorSamples bounds BOTH the per-worker sample slice and the merged total.
const maxErrorSamples = 10

// wordCountFlush is how many words a worker accumulates locally before folding
// them into the shared atomic counter — coarse enough to avoid per-word
// cache-line contention across workers, fine enough to keep progress live
// (worst-case progress lag is workers * wordCountFlush words).
const wordCountFlush = 1 << 13

// cancelCheckInterval is how often (in words) a worker polls the context for
// cancellation — frequent enough to stop promptly, rare enough to be free.
const cancelCheckInterval = 1024

// OpenFunc opens a file for reading; injectable for testing. When the returned
// value also implements io.ReaderAt/io.Seeker (as *os.File does), large files
// are split into byte-range chunks and read in parallel.
type OpenFunc func(path string) (io.ReadCloser, error)

func osOpen(path string) (io.ReadCloser, error) { return os.Open(path) }

// Config configures a pipeline run.
type Config struct {
	Workers   int
	OutPath   string // absolute; excluded during discovery by the caller
	Open      OpenFunc
	ChunkSize int64 // split files larger than this into parallel chunks; <=0 disables
	CountOnly bool  // retain only occurrence counts, not member spellings (bounds memory)
}

// fileState tracks a file's outstanding chunks so FilesDone is incremented once,
// only after every chunk of that file has completed with no error.
type fileState struct {
	remaining atomic.Int64
	failed    atomic.Bool
}

// markFailed flags the file as failed and reports whether this is the FIRST
// failure for the file. Errors and error samples are recorded per file, not per
// chunk: a file split into 20 chunks that all fail to open yields one error, not
// twenty — preserving the per-file failure contract.
func (fs *fileState) markFailed() (first bool) {
	return !fs.failed.Swap(true)
}

// done records one chunk's completion; when the last chunk of a clean file
// finishes it bumps FilesDone. A cancelled chunk must NOT call this — leaving
// remaining > 0 keeps the file uncounted, which is the intended contract.
func (fs *fileState) done(c *progress.Counters) {
	if fs.remaining.Add(-1) == 0 && !fs.failed.Load() {
		c.FilesDone.Add(1)
	}
}

// chunkJob is one byte range of one file, plus its file's shared completion state.
type chunkJob struct {
	path       string
	start, end int64
	fs         *fileState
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
func Discover(dir, outAbsPath string) ([]Job, int, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, 0, err
	}
	var jobs []Job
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
		jobs = append(jobs, Job{Path: abs, Size: info.Size()})
	}
	return jobs, skipped, nil
}

// Run scans jobs with a bounded worker pool and returns the merged result.
// Large files are split into byte-range chunks so a single big file is read
// across all workers, not stuck on one. FilesTotal/FilesDone count files (not
// chunks): a file counts done only when all its chunks finish cleanly.
func Run(ctx context.Context, cfg Config, jobs []Job, c *progress.Counters) *Result {
	c.FilesTotal.Store(int64(len(jobs)))
	open := cfg.Open
	if open == nil {
		open = osOpen
	}
	workers := cfg.Workers
	if workers < 1 {
		workers = 1
	}

	// Plan chunks up front (cheap: a few boundary probes per large file).
	var chunks []chunkJob
	for _, j := range jobs {
		spans := planSpans(open, j, cfg.ChunkSize)
		fs := &fileState{}
		fs.remaining.Store(int64(len(spans)))
		for _, s := range spans {
			chunks = append(chunks, chunkJob{path: j.Path, start: s.start, end: s.end, fs: fs})
		}
	}

	newAgg := aggregate.New
	if cfg.CountOnly {
		newAgg = aggregate.NewCountOnly
	}
	aggs := make([]*aggregate.Aggregator, workers)
	samples := make([][]ErrorSample, workers)
	for i := range aggs {
		aggs[i] = newAgg()
	}

	jobCh := make(chan chunkJob)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			for cj := range jobCh {
				processChunk(ctx, cj, open, aggs[idx], c, idx, &samples[idx])
			}
		}(i)
	}

feed:
	for _, cj := range chunks {
		select {
		case <-ctx.Done():
			break feed
		case jobCh <- cj:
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

// processChunk reads one byte range of a file into the worker's aggregator.
// Word counts are folded into the shared counter in batches (wordCountFlush) to
// avoid per-word atomic contention across workers.
func processChunk(ctx context.Context, cj chunkJob, open OpenFunc, agg *aggregate.Aggregator, c *progress.Counters, idx int, samples *[]ErrorSample) {
	// A panic in one chunk (a bug, a pathological input) must not crash the whole
	// run: recover it, record it as that file's error, and let other chunks and
	// files continue. Words already aggregated before the panic remain.
	defer func() {
		if r := recover(); r != nil {
			recordChunkError(cj, fmt.Errorf("panic processing %s: %v", cj.path, r), c, samples)
		}
	}()

	rc, err := open(cj.path)
	if err != nil {
		recordChunkError(cj, err, c, samples)
		return
	}
	defer func() { _ = rc.Close() }() // read handle: a close error is not actionable

	reader, err := chunkReader(rc, cj.start, cj.end)
	if err != nil {
		recordChunkError(cj, err, c, samples)
		return
	}

	tk := tokenize.New(reader)
	var batch int64
	n := 0
	for {
		if n%cancelCheckInterval == 0 && ctx.Err() != nil {
			c.Words.Add(batch) // partial words remain counted
			return             // cancelled: do not finish() -> file stays uncounted
		}
		w, ok := tk.Next()
		if !ok {
			break
		}
		if agg.Add(w) {
			// New group: republish size so the reporter's sum stays an upper bound.
			c.SetGroupSize(idx, agg.Len())
		}
		batch++
		n++
		if batch == wordCountFlush {
			c.Words.Add(batch)
			batch = 0
		}
	}
	c.Words.Add(batch)
	c.SetGroupSize(idx, agg.Len())
	if err := tk.Err(); err != nil {
		recordChunkError(cj, err, c, samples)
		return
	}
	cj.fs.done(c)
}

// recordChunkError attributes a chunk failure to its file: the counter and
// sample are recorded only for the file's first failing chunk (markFailed), then
// the chunk is marked done so the file's remaining-chunk count still reaches zero.
func recordChunkError(cj chunkJob, err error, c *progress.Counters, samples *[]ErrorSample) {
	if cj.fs.markFailed() {
		c.Errors.Add(1)
		appendSample(samples, cj.path, err)
	}
	cj.fs.done(c)
}

// chunkReader positions rc at the chunk's start and bounds it to the chunk's
// length. start>0 requires a seekable handle (always true for the *os.File that
// planSpans permits chunking on); a non-seekable handle falls back to skipping
// bytes sequentially, which only occurs on the [0,end) whole-file path anyway.
func chunkReader(rc io.ReadCloser, start, end int64) (io.Reader, error) {
	if start > 0 {
		if s, ok := rc.(io.Seeker); ok {
			if _, err := s.Seek(start, io.SeekStart); err != nil {
				return nil, err
			}
		} else if _, err := io.CopyN(io.Discard, rc, start); err != nil {
			return nil, err
		}
	}
	return io.LimitReader(rc, end-start), nil
}

func appendSample(s *[]ErrorSample, path string, err error) {
	if len(*s) < maxErrorSamples {
		*s = append(*s, ErrorSample{Path: path, Err: err})
	}
}
