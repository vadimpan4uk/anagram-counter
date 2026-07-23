package pipeline

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/vadimpan4uk/anagram-counter/internal/progress"
)

func writeFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	abs, _ := filepath.Abs(p)
	return abs
}

func TestDiscoverSkipsNonRegularAndOut(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "a.txt", "listen")
	out := writeFile(t, dir, "anagram-groups.txt", "old output")
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	jobs, skipped, err := Discover(dir, out)
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 1 || !strings.HasSuffix(jobs[0].Path, "a.txt") {
		t.Fatalf("jobs = %v, want just a.txt", jobs)
	}
	if skipped != 1 { // the subdirectory; the -out file is excluded, not skipped
		t.Fatalf("skipped = %d, want 1", skipped)
	}
}

func TestDiscoverSkipsSymlink(t *testing.T) {
	dir := t.TempDir()
	realPath := writeFile(t, dir, "real.txt", "listen")
	link := filepath.Join(dir, "link.txt")
	if err := os.Symlink(realPath, link); err != nil {
		t.Skipf("symlink not supported here: %v", err)
	}
	jobs, skipped, err := Discover(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 1 || !strings.HasSuffix(jobs[0].Path, "real.txt") {
		t.Fatalf("jobs = %v, want only real.txt (symlink skipped)", jobs)
	}
	if skipped != 1 { // the symlink is skipped, not followed
		t.Fatalf("skipped = %d, want 1 (the symlink)", skipped)
	}
}

// midErrReader yields one chunk of words, then fails — simulating a file that
// errors partway through reading.
type midErrReader struct{ done bool }

func (r *midErrReader) Read(p []byte) (int, error) {
	if !r.done {
		r.done = true
		return copy(p, []byte("listen silent ")), nil
	}
	return 0, errors.New("mid-read boom")
}

func (r *midErrReader) Close() error { return nil }

func TestRunMidReadErrorKeepsPartialWords(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "a.txt", "dog god") // reads cleanly
	// The file's declared size must exceed the bytes the fake yields before it
	// errors, so the chunk's LimitReader doesn't stop cleanly before the error.
	bad := writeFile(t, dir, "b.txt", strings.Repeat("z", 100))
	jobs, _, _ := Discover(dir, "")
	c := progress.NewCounters(1)
	cfg := Config{Workers: 1, Open: func(p string) (io.ReadCloser, error) {
		if p == bad {
			return &midErrReader{}, nil
		}
		return os.Open(p)
	}}
	res := Run(context.Background(), cfg, jobs, c)

	if c.Errors.Load() != 1 {
		t.Fatalf("errors = %d, want 1", c.Errors.Load())
	}
	if c.FilesDone.Load() != 1 { // only the clean file counts as fully processed
		t.Fatalf("filesDone = %d, want 1", c.FilesDone.Load())
	}
	// Words read before the error remain in the partial result (not rolled back).
	if res.Groups["eilnst"] == nil {
		t.Fatal("partial words (listen/silent) from the mid-read file should remain")
	}
	if len(res.ErrorSamples) != 1 {
		t.Fatalf("error samples = %d, want 1", len(res.ErrorSamples))
	}
}

func TestRunChunkedSingleFileMatchesWhole(t *testing.T) {
	dir := t.TempDir()
	// One file big enough to split many ways at a tiny chunk size.
	content := strings.Repeat("listen silent dog god elbow below 12 21 ", 2000)
	writeFile(t, dir, "big.txt", content)
	jobs, _, _ := Discover(dir, "")

	// Whole-file baseline (chunking disabled).
	cWhole := progress.NewCounters(4)
	whole := Run(context.Background(), Config{Workers: 4, ChunkSize: 0}, jobs, cWhole)

	// Same file forced into many chunks read in parallel.
	cChunk := progress.NewCounters(4)
	chunked := Run(context.Background(), Config{Workers: 4, ChunkSize: 256}, jobs, cChunk)

	if cWhole.Words.Load() != cChunk.Words.Load() {
		t.Fatalf("word count differs: whole=%d chunked=%d", cWhole.Words.Load(), cChunk.Words.Load())
	}
	if cChunk.FilesDone.Load() != 1 { // counts FILES, not the many chunks
		t.Fatalf("chunked filesDone = %d, want 1", cChunk.FilesDone.Load())
	}
	if len(whole.Groups) != len(chunked.Groups) {
		t.Fatalf("group count differs: whole=%d chunked=%d", len(whole.Groups), len(chunked.Groups))
	}
	for key, wg := range whole.Groups {
		cg := chunked.Groups[key]
		if cg == nil || cg.Occurrences != wg.Occurrences || len(cg.Members) != len(wg.Members) {
			t.Fatalf("group %q differs: whole=%+v chunked=%+v", key, wg, cg)
		}
	}
}

func TestRunChunkedFileErrorsDedupedPerFile(t *testing.T) {
	dir := t.TempDir()
	// ~7 KB -> planned into many chunks at ChunkSize 256.
	writeFile(t, dir, "big.txt", strings.Repeat("listen silent ", 500))
	jobs, _, _ := Discover(dir, "")

	// First open() is planning (succeed, so the file splits into many chunks);
	// every chunk open after that fails.
	var calls atomic.Int32
	cfg := Config{Workers: 4, ChunkSize: 256, Open: func(p string) (io.ReadCloser, error) {
		if calls.Add(1) == 1 {
			return os.Open(p)
		}
		return nil, errors.New("boom")
	}}
	c := progress.NewCounters(4)
	res := Run(context.Background(), cfg, jobs, c)

	// A file split into many failing chunks must count as ONE error, not one per
	// chunk — the per-file failure contract.
	if c.Errors.Load() != 1 {
		t.Fatalf("errors = %d, want 1 (per file, not per chunk)", c.Errors.Load())
	}
	if len(res.ErrorSamples) != 1 {
		t.Fatalf("error samples = %d, want 1", len(res.ErrorSamples))
	}
	if c.FilesDone.Load() != 0 {
		t.Fatalf("filesDone = %d, want 0", c.FilesDone.Load())
	}
}

// panicReader panics on the first read, simulating a bug or pathological input
// that would otherwise crash the worker goroutine.
type panicReader struct{}

func (panicReader) Read([]byte) (int, error) { panic("boom in read") }
func (panicReader) Close() error             { return nil }

func TestRunRecoversFromPanic(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "a.txt", "listen silent") // reads cleanly
	panicky := writeFile(t, dir, "b.txt", "x")
	jobs, _, _ := Discover(dir, "")
	c := progress.NewCounters(1)
	cfg := Config{Workers: 1, Open: func(p string) (io.ReadCloser, error) {
		if p == panicky {
			return panicReader{}, nil
		}
		return os.Open(p)
	}}

	// Must not crash the test: the panic is recovered and recorded as a file error.
	res := Run(context.Background(), cfg, jobs, c)

	if c.Errors.Load() != 1 {
		t.Fatalf("errors = %d, want 1 (panic recorded as a file error)", c.Errors.Load())
	}
	if len(res.ErrorSamples) != 1 {
		t.Fatalf("error samples = %d, want 1", len(res.ErrorSamples))
	}
	if c.FilesDone.Load() != 1 { // the healthy file still completes
		t.Fatalf("filesDone = %d, want 1", c.FilesDone.Load())
	}
	if res.Groups["eilnst"] == nil {
		t.Fatal("the healthy file's words should still be aggregated")
	}
}

func TestRunCountOnly(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "a.txt", "listen silent")
	writeFile(t, dir, "b.txt", "dog god listen")
	jobs, _, _ := Discover(dir, "")
	c := progress.NewCounters(2)
	res := Run(context.Background(), Config{Workers: 2, CountOnly: true}, jobs, c)

	if c.Words.Load() != 5 {
		t.Fatalf("words = %d, want 5", c.Words.Load())
	}
	g := res.Groups["eilnst"]
	if g == nil || g.Occurrences != 3 {
		t.Fatalf("eilnst = %+v, want occ 3", g)
	}
	if g.Members != nil {
		t.Fatalf("count-only must not retain members, got %v", g.Members)
	}
}

func TestRunCountsWordsAndGroups(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "a.txt", "listen silent")
	writeFile(t, dir, "b.txt", "dog god listen")
	jobs, _, _ := Discover(dir, "")
	c := progress.NewCounters(2)
	res := Run(context.Background(), Config{Workers: 2}, jobs, c)
	if c.Words.Load() != 5 {
		t.Fatalf("words = %d, want 5", c.Words.Load())
	}
	if c.FilesDone.Load() != 2 {
		t.Fatalf("filesDone = %d, want 2", c.FilesDone.Load())
	}
	if res.Groups["eilnst"].Occurrences != 3 {
		t.Fatalf("eilnst occ = %d, want 3", res.Groups["eilnst"].Occurrences)
	}
}

// Deterministic read error via injected opener — no chmod, root-safe.
func TestRunOpenErrorIsRecorded(t *testing.T) {
	dir := t.TempDir()
	good := writeFile(t, dir, "a.txt", "listen")
	bad := writeFile(t, dir, "bad.txt", "ignored")
	jobs, _, _ := Discover(dir, "")
	c := progress.NewCounters(1)
	cfg := Config{Workers: 1, Open: func(p string) (io.ReadCloser, error) {
		if p == bad {
			return nil, errors.New("injected open failure")
		}
		return os.Open(p)
	}}
	res := Run(context.Background(), cfg, jobs, c)
	if c.Errors.Load() != 1 {
		t.Fatalf("errors = %d, want 1", c.Errors.Load())
	}
	if c.FilesDone.Load() != 1 { // only the good file finished
		t.Fatalf("filesDone = %d, want 1", c.FilesDone.Load())
	}
	if len(res.ErrorSamples) != 1 {
		t.Fatalf("error samples = %d, want 1", len(res.ErrorSamples))
	}
	_ = good
}

func TestRunPreCancelledContextDrains(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "a.txt", "listen silent")
	writeFile(t, dir, "b.txt", "dog god listen")
	jobs, _, err := Discover(dir, "")
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	c := progress.NewCounters(2)
	res := Run(ctx, Config{Workers: 2}, jobs, c)
	if res == nil {
		t.Fatal("Run returned nil result")
	}
	if res.Groups == nil {
		t.Fatal("Run returned nil Groups map")
	}
	if c.FilesDone.Load() > int64(len(jobs)) {
		t.Fatalf("filesDone = %d, want <= %d", c.FilesDone.Load(), len(jobs))
	}
}

func BenchmarkRun(b *testing.B) {
	dir := b.TempDir()
	content := strings.Repeat("listen silent dog god hello world 12 21 ", 5000)
	for i := 0; i < 4; i++ {
		p := filepath.Join(dir, "f"+string(rune('a'+i))+".txt")
		os.WriteFile(p, []byte(content), 0o644)
	}
	jobs, _, _ := Discover(dir, "")
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		c := progress.NewCounters(4)
		Run(context.Background(), Config{Workers: 4}, jobs, c)
	}
}
