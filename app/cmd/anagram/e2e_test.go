package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestEndToEndTestdata(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out.tsv")
	opts, err := parseArgs([]string{"-out", out, "-progress", "50ms", "-min-members", "2", "../../testdata"})
	if err != nil {
		t.Fatal(err)
	}
	opts.Progress = 50 * time.Millisecond
	var stdout, stderr strings.Builder
	if code := run(context.Background(), opts, &stdout, &stderr); code != 0 {
		t.Fatalf("exit = %d, want 0; stderr=%s", code, stderr.String())
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	// listen/silent appear 2x each across the two files => occurrences 4.
	if !strings.Contains(text, "eilnst") {
		t.Fatalf("expected eilnst group in TSV:\n%s", text)
	}
	// -min-members 2 must drop singletons like "night".
	if strings.Contains(text, "\tnight\n") {
		t.Fatal("singleton 'night' should be filtered by -min-members 2")
	}
}
