package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseArgsValidation(t *testing.T) {
	bad := [][]string{
		{},                             // no positional
		{"a", "b"},                     // two positionals
		{"-workers", "0", "dir"},       // workers must be > 0
		{"-progress", "0s", "dir"},     // progress must be > 0
		{"-top", "-1", "dir"},          // top must be >= 0
		{"-min-members", "0", "dir"},   // min-members must be >= 1
		{"-mem-limit-mb", "-1", "dir"}, // mem-limit must be >= 0
		{"-count-only", "-min-members", "2", "dir"}, // count-only can't filter members
	}
	for _, args := range bad {
		if _, err := parseArgs(args); err == nil {
			t.Fatalf("parseArgs(%v) expected error", args)
		}
	}
	if _, err := parseArgs([]string{"-workers", "2", "somedir"}); err != nil {
		t.Fatalf("valid args errored: %v", err)
	}
	// count-only with default min-members (1) is valid.
	if _, err := parseArgs([]string{"-count-only", "-mem-limit-mb", "512", "somedir"}); err != nil {
		t.Fatalf("valid count-only args errored: %v", err)
	}
}

func TestRunCountOnlyEndToEnd(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("listen silent dog god"), 0o644)
	out := filepath.Join(dir, "out.tsv")
	opts, err := parseArgs([]string{"-count-only", "-out", out, "-progress", "50ms", dir})
	if err != nil {
		t.Fatal(err)
	}
	var stdout, stderr strings.Builder
	if code := run(context.Background(), opts, &stdout, &stderr); code != 0 {
		t.Fatalf("exit = %d, want 0; stderr=%s", code, stderr.String())
	}
	// Group is present with its count; the TSV member column is empty.
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "eilnst") {
		t.Fatalf("TSV missing eilnst group:\n%s", data)
	}
	if strings.Contains(string(data), "listen,silent") {
		t.Fatalf("count-only TSV must not list members:\n%s", data)
	}
}

func TestRunHappyPath(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("listen silent dog god"), 0o644)
	out := filepath.Join(dir, "result.tsv")
	opts, err := parseArgs([]string{"-out", out, "-progress", "50ms", dir})
	if err != nil {
		t.Fatal(err)
	}
	var stdout, stderr strings.Builder
	code := run(context.Background(), opts, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit = %d, want 0; stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "eilnst") {
		t.Fatalf("stdout missing group; got:\n%s", stdout.String())
	}
	if !strings.Contains(stdout.String(), "groups identified") {
		t.Fatal("summary must show 'groups identified'")
	}
	data, err := os.ReadFile(out)
	if err != nil || !strings.Contains(string(data), "eilnst") {
		t.Fatalf("TSV output missing; err=%v", err)
	}
}

func TestRunEmptyDirIsSuccess(t *testing.T) {
	dir := t.TempDir()
	opts, _ := parseArgs([]string{"-out", filepath.Join(t.TempDir(), "o.tsv"), dir})
	var stdout, stderr strings.Builder
	if code := run(context.Background(), opts, &stdout, &stderr); code != 0 {
		t.Fatalf("empty dir exit = %d, want 0", code)
	}
}

func TestRunMissingDirIsPreflightError(t *testing.T) {
	opts, _ := parseArgs([]string{filepath.Join(t.TempDir(), "nope")})
	var stdout, stderr strings.Builder
	if code := run(context.Background(), opts, &stdout, &stderr); code != 1 {
		t.Fatalf("missing dir exit = %d, want 1", code)
	}
}

func TestRunCancelledContextReturns130(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("listen silent"), 0o644)
	out := filepath.Join(t.TempDir(), "result.tsv")
	opts, err := parseArgs([]string{"-out", out, "-progress", "50ms", dir})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var stdout, stderr strings.Builder
	code := run(ctx, opts, &stdout, &stderr)
	if code != 130 {
		t.Fatalf("exit = %d, want 130; stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if _, err := os.Stat(out); err != nil {
		t.Fatalf("expected -out file to exist (partial report); stat err=%v", err)
	}
}

func TestRunOutWriteErrorIsFatal(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("listen"), 0o644)
	// -out points at a directory path -> create fails.
	badOut := t.TempDir()
	opts, _ := parseArgs([]string{"-out", badOut, dir})
	opts.Progress = 50 * time.Millisecond
	var stdout, stderr strings.Builder
	if code := run(context.Background(), opts, &stdout, &stderr); code != 1 {
		t.Fatalf("out write error exit = %d, want 1", code)
	}
}
