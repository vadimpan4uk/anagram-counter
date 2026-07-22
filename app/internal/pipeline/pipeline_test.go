package pipeline

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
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
	if len(jobs) != 1 || !strings.HasSuffix(jobs[0], "a.txt") {
		t.Fatalf("jobs = %v, want just a.txt", jobs)
	}
	if skipped != 1 { // the subdirectory; the -out file is excluded, not skipped
		t.Fatalf("skipped = %d, want 1", skipped)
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
