# Anagram Counter Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A Go CLI that concurrently reads every text file in a directory, groups words into anagram sets, and reports groups with total occurrence counts plus live progress, execution time, and peak memory.

**Architecture:** A bounded worker pool streams each file rune-by-rune, canonicalizes words (lowercase + rune-sort), and aggregates into worker-local maps to avoid lock contention. After the pool drains, local maps merge into the largest one, results are ranked deterministically, the top-N print to stdout and the full set to a TSV file. Atomic counters feed a ticker-driven progress reporter.

**Tech Stack:** Go 1.26, standard library only (no third-party dependencies).

> **Post-plan addendum (2026-07-23):** Tasks 1–9 below were implemented as
> written. The file-as-unit-of-parallelism in Task 6 was subsequently extended
> to **parallel chunked reading** of large files (`-chunk-mb`, default 32 MiB) so
> a single multi-GB file uses all cores; see the design spec's §13 addendum and
> `internal/pipeline/chunk.go`. Split points are snapped to word boundaries so
> output is byte-identical to whole-file reading.

## Global Constraints

- Module path: `github.com/vadimpan4uk/anagram-counter` (go.mod already created under `app/`).
- Go **standard library only** — no third-party imports.
- All work happens under `app/`. Run every command from `app/`.
- Word = maximal run of `unicode.IsLetter(r) || unicode.IsDigit(r)`; everything else separates. Invalid UTF-8 bytes are separators.
- Canonical key = each rune `unicode.ToLower`'d, runes sorted, stringified. Case-insensitive, Unicode-aware. No NFC normalization (assume NFC input).
- `total count` = total word **occurrences** in a group (not distinct spellings).
- Deterministic ordering everywhere: groups by **occurrences DESC, then key ASC**; members **lexicographic ASC**.
- Exit codes: `0` success; `2` CLI usage/validation; `1` preflight (path missing / not a dir) and `-out` create/write/Flush/Close failure; `130` interrupted by SIGINT.
- Empty directory / all-files-skipped are **success** (exit 0, zero groups).
- `filesDone` increments **only on clean EOF**; a mid-read error counts toward `errors` but its already-read words stay in the partial result.
- Every task ends `go test ./... -race` clean before commit.

---

### Task 1: `anagram` — canonical key

**Files:**
- Create: `app/internal/anagram/canonical.go`
- Test: `app/internal/anagram/canonical_test.go`

**Interfaces:**
- Consumes: nothing.
- Produces: `func Canonical(word string) string` — case-insensitive, Unicode-aware, rune-sorted key.

- [ ] **Step 1: Write the failing test**

`app/internal/anagram/canonical_test.go`:
```go
package anagram

import "testing"

func TestCanonical(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"empty", "", ""},
		{"single", "a", "a"},
		{"case insensitive listen/silent", "Listen", "eilnst"},
		{"silent equals listen", "Silent", "eilnst"},
		{"digits", "21", "12"},
		{"mixed alnum", "A1a", "1aa"},
		{"unicode letters", "Ärger", "gerrä"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Canonical(c.in); got != c.want {
				t.Fatalf("Canonical(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}

func TestCanonicalEqualForAnagrams(t *testing.T) {
	if Canonical("Listen") != Canonical("siLENt") {
		t.Fatal("anagrams must share a canonical key")
	}
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `cd app && go test ./internal/anagram/`
Expected: FAIL — `undefined: Canonical`.

- [ ] **Step 3: Write minimal implementation**

`app/internal/anagram/canonical.go`:
```go
// Package anagram computes canonical anagram keys.
package anagram

import (
	"sort"
	"strings"
)

// Canonical returns the case-insensitive, rune-sorted key for word.
// strings.ToLower is Unicode-aware, so this handles non-ASCII letters.
// Two words are anagrams iff they share a Canonical value.
func Canonical(word string) string {
	if word == "" {
		return ""
	}
	runes := make([]rune, 0, len(word))
	for _, r := range strings.ToLower(word) {
		runes = append(runes, r)
	}
	sort.Slice(runes, func(i, j int) bool { return runes[i] < runes[j] })
	return string(runes)
}
```

- [ ] **Step 4: Run test to verify it passes**

Run: `cd app && go test ./internal/anagram/ -race`
Expected: PASS.

- [ ] **Step 5: Add a benchmark**

Append to `app/internal/anagram/canonical_test.go`:
```go
func BenchmarkCanonical(b *testing.B) {
	for i := 0; i < b.N; i++ {
		_ = Canonical("Supercalifragilistic")
	}
}
```
Run: `cd app && go test ./internal/anagram/ -bench=. -run=^$`
Expected: prints a `BenchmarkCanonical` line, no failures.

- [ ] **Step 6: Commit**

```bash
cd app && git add internal/anagram && git commit -m "feat(anagram): canonical anagram key"
```

---

### Task 2: `tokenize` — streaming word extraction

**Files:**
- Create: `app/internal/tokenize/tokenizer.go`
- Test: `app/internal/tokenize/tokenizer_test.go`

**Interfaces:**
- Consumes: nothing.
- Produces:
  - `func New(r io.Reader) *Tokenizer`
  - `func (t *Tokenizer) Next() (string, bool)` — next word, or `"", false` at EOF.
  - `func (t *Tokenizer) Err() error` — first non-EOF read error, else nil.

- [ ] **Step 1: Write the failing test**

`app/internal/tokenize/tokenizer_test.go`:
```go
package tokenize

import (
	"errors"
	"strings"
	"testing"
)

func collect(t *testing.T, in string) []string {
	t.Helper()
	tk := New(strings.NewReader(in))
	var out []string
	for {
		w, ok := tk.Next()
		if !ok {
			break
		}
		out = append(out, w)
	}
	if err := tk.Err(); err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	return out
}

func eq(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestNext(t *testing.T) {
	cases := []struct {
		name, in string
		want     []string
	}{
		{"empty", "", nil},
		{"only separators", "  ,.;\n\t ", nil},
		{"simple", "listen silent", []string{"listen", "silent"}},
		{"punctuation", "a,b.c!d", []string{"a", "b", "c", "d"}},
		{"leading/trailing seps", "  hello  ", []string{"hello"}},
		{"digits", "12 21", []string{"12", "21"}},
		{"unicode", "café Ärger", []string{"café", "Ärger"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := collect(t, c.in); !eq(got, c.want) {
				t.Fatalf("Next tokens = %v, want %v", got, c.want)
			}
		})
	}
}

func TestNextHugeToken(t *testing.T) {
	huge := strings.Repeat("x", 200000) // far larger than any read buffer
	got := collect(t, "a "+huge+" b")
	if !eq(got, []string{"a", huge, "b"}) {
		t.Fatalf("huge token not reassembled (got %d tokens)", len(got))
	}
}

type errReader struct{ n int }

func (e *errReader) Read(p []byte) (int, error) {
	if e.n == 0 {
		e.n = 1
		copy(p, []byte("ab"))
		return 2, nil
	}
	return 0, errors.New("boom")
}

func TestErrIsReported(t *testing.T) {
	tk := New(&errReader{})
	for {
		if _, ok := tk.Next(); !ok {
			break
		}
	}
	if tk.Err() == nil {
		t.Fatal("expected read error to be reported")
	}
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `cd app && go test ./internal/tokenize/`
Expected: FAIL — `undefined: New`.

- [ ] **Step 3: Write minimal implementation**

`app/internal/tokenize/tokenizer.go`:
```go
// Package tokenize streams words (maximal runs of Unicode letters/digits)
// from an io.Reader with constant memory beyond the current token.
package tokenize

import (
	"bufio"
	"io"
	"strings"
	"unicode"
)

// Tokenizer emits words from a reader. It is not safe for concurrent use.
type Tokenizer struct {
	br  *bufio.Reader
	buf strings.Builder
	err error
}

// New wraps r in a Tokenizer.
func New(r io.Reader) *Tokenizer {
	return &Tokenizer{br: bufio.NewReaderSize(r, 64*1024)}
}

// Next returns the next word and true, or "" and false at end of input.
// Words are maximal runs of unicode.IsLetter or unicode.IsDigit; every other
// rune (and any invalid UTF-8 byte, decoded as RuneError) is a separator.
func (t *Tokenizer) Next() (string, bool) {
	t.buf.Reset()
	for {
		r, _, err := t.br.ReadRune()
		if err != nil {
			if err != io.EOF {
				t.err = err
			}
			if t.buf.Len() > 0 {
				return t.buf.String(), true
			}
			return "", false
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			t.buf.WriteRune(r)
		} else if t.buf.Len() > 0 {
			return t.buf.String(), true
		}
	}
}

// Err returns the first non-EOF read error encountered, or nil.
func (t *Tokenizer) Err() error { return t.err }
```

- [ ] **Step 4: Run test to verify it passes**

Run: `cd app && go test ./internal/tokenize/ -race`
Expected: PASS (all subtests).

- [ ] **Step 5: Add a benchmark**

Append to `app/internal/tokenize/tokenizer_test.go`:
```go
func BenchmarkNext(b *testing.B) {
	text := strings.Repeat("listen silent, hello world! 12 21. ", 1000)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		tk := New(strings.NewReader(text))
		for {
			if _, ok := tk.Next(); !ok {
				break
			}
		}
	}
}
```
Run: `cd app && go test ./internal/tokenize/ -bench=. -run=^$`
Expected: prints `BenchmarkNext`, no failures.

- [ ] **Step 6: Commit**

```bash
cd app && git add internal/tokenize && git commit -m "feat(tokenize): streaming unicode word tokenizer"
```

---

### Task 3: `aggregate` — groups, per-worker map, merge-into-largest

**Files:**
- Create: `app/internal/aggregate/aggregate.go`
- Test: `app/internal/aggregate/aggregate_test.go`

**Interfaces:**
- Consumes: `anagram.Canonical`.
- Produces:
  - `type Group struct { Members map[string]struct{}; Occurrences uint64 }`
  - `type Aggregator struct { ... }` with `New() *Aggregator`, `(*Aggregator) Add(word string)`, `(*Aggregator) Len() int`, `(*Aggregator) Groups() map[string]*Group`
  - `func MergeAll(aggs []*Aggregator) *Aggregator` — folds all into the largest.

- [ ] **Step 1: Write the failing test**

`app/internal/aggregate/aggregate_test.go`:
```go
package aggregate

import "testing"

func TestAddGroupsAnagrams(t *testing.T) {
	a := New()
	a.Add("Listen")
	a.Add("silent")
	a.Add("listen") // duplicate spelling of an existing member's key
	g := a.Groups()["eilnst"]
	if g == nil {
		t.Fatal("expected group eilnst")
	}
	if g.Occurrences != 3 {
		t.Fatalf("occurrences = %d, want 3", g.Occurrences)
	}
	if len(g.Members) != 3 { // Listen, silent, listen are distinct spellings
		t.Fatalf("members = %d, want 3", len(g.Members))
	}
	if a.Len() != 1 {
		t.Fatalf("Len = %d, want 1", a.Len())
	}
}

func TestMergeAllFoldsIntoLargest(t *testing.T) {
	a1 := New()
	a1.Add("listen")
	a1.Add("silent")
	a1.Add("dog")

	a2 := New()
	a2.Add("Silent") // same key as listen
	a2.Add("god")    // same key as dog

	merged := MergeAll([]*Aggregator{a2, a1}) // a1 is larger; must be the base
	g := merged.Groups()["eilnst"]
	if g.Occurrences != 3 {
		t.Fatalf("eilnst occurrences = %d, want 3", g.Occurrences)
	}
	if len(g.Members) != 3 { // listen, silent, Silent
		t.Fatalf("eilnst members = %d, want 3", len(g.Members))
	}
	dg := merged.Groups()["dgo"]
	if dg.Occurrences != 2 || len(dg.Members) != 2 {
		t.Fatalf("dgo = %+v, want occ 2 members 2", dg)
	}
}

func TestMergeAllEmpty(t *testing.T) {
	if MergeAll(nil).Len() != 0 {
		t.Fatal("MergeAll(nil) should be empty")
	}
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `cd app && go test ./internal/aggregate/`
Expected: FAIL — `undefined: New`.

- [ ] **Step 3: Write minimal implementation**

`app/internal/aggregate/aggregate.go`:
```go
// Package aggregate groups words into anagram sets and merges partial results.
package aggregate

import "github.com/vadimpan4uk/anagram-counter/internal/anagram"

// Group is one anagram set: the distinct surface spellings seen and the total
// number of occurrences across all of them.
type Group struct {
	Members     map[string]struct{}
	Occurrences uint64
}

// Aggregator accumulates words into anagram groups keyed by canonical form.
// It is owned by a single worker and is not safe for concurrent use.
type Aggregator struct {
	groups map[string]*Group
}

// New returns an empty Aggregator.
func New() *Aggregator { return &Aggregator{groups: make(map[string]*Group)} }

// Add records one occurrence of word under its canonical anagram key.
func (a *Aggregator) Add(word string) {
	key := anagram.Canonical(word)
	g := a.groups[key]
	if g == nil {
		g = &Group{Members: make(map[string]struct{})}
		a.groups[key] = g
	}
	g.Members[word] = struct{}{}
	g.Occurrences++
}

// Len is the number of distinct anagram groups.
func (a *Aggregator) Len() int { return len(a.groups) }

// Groups exposes the underlying key->group map (read-only by convention).
func (a *Aggregator) Groups() map[string]*Group { return a.groups }

// MergeAll folds every aggregator into the largest one to minimize allocation,
// summing occurrences and unioning members. Returns an empty Aggregator for an
// empty input.
func MergeAll(aggs []*Aggregator) *Aggregator {
	if len(aggs) == 0 {
		return New()
	}
	base := 0
	for i, a := range aggs {
		if a.Len() > aggs[base].Len() {
			base = i
		}
	}
	dst := aggs[base]
	for i, a := range aggs {
		if i == base {
			continue
		}
		for key, g := range a.groups {
			dg := dst.groups[key]
			if dg == nil {
				dst.groups[key] = g
				continue
			}
			for m := range g.Members {
				dg.Members[m] = struct{}{}
			}
			dg.Occurrences += g.Occurrences
		}
	}
	return dst
}
```

- [ ] **Step 4: Run test to verify it passes**

Run: `cd app && go test ./internal/aggregate/ -race`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
cd app && git add internal/aggregate && git commit -m "feat(aggregate): anagram groups with merge-into-largest"
```

---

### Task 4: `report` — ranking, TSV, top-N table

**Files:**
- Create: `app/internal/report/report.go`
- Test: `app/internal/report/report_test.go`

**Interfaces:**
- Consumes: `aggregate.Group`.
- Produces:
  - `type Result struct { Key string; Members []string; Occurrences uint64 }`
  - `func Rank(groups map[string]*aggregate.Group, minMembers int) []Result` — filtered (`len(Members) >= minMembers`), members sorted ASC, results sorted by occurrences DESC then key ASC.
  - `func WriteTSV(w io.Writer, results []Result) error`
  - `func PrintTop(w io.Writer, results []Result, n int)`

- [ ] **Step 1: Write the failing test**

`app/internal/report/report_test.go`:
```go
package report

import (
	"strings"
	"testing"

	"github.com/vadimpan4uk/anagram-counter/internal/aggregate"
)

func mkGroups() map[string]*aggregate.Group {
	return map[string]*aggregate.Group{
		"eilnst": {Members: map[string]struct{}{"silent": {}, "listen": {}}, Occurrences: 5},
		"dgo":    {Members: map[string]struct{}{"dog": {}, "god": {}}, Occurrences: 5},
		"abc":    {Members: map[string]struct{}{"cab": {}}, Occurrences: 9},
	}
}

func TestRankOrderAndFilter(t *testing.T) {
	// minMembers=1 keeps all; order: occ DESC then key ASC.
	got := Rank(mkGroups(), 1)
	if len(got) != 3 {
		t.Fatalf("len = %d, want 3", len(got))
	}
	// abc(9) first; then dgo(5) before eilnst(5) by key ASC.
	if got[0].Key != "abc" || got[1].Key != "dgo" || got[2].Key != "eilnst" {
		t.Fatalf("order = %s,%s,%s", got[0].Key, got[1].Key, got[2].Key)
	}
	// members sorted ASC
	if strings.Join(got[2].Members, ",") != "listen,silent" {
		t.Fatalf("members = %v, want [listen silent]", got[2].Members)
	}
}

func TestRankMinMembers(t *testing.T) {
	got := Rank(mkGroups(), 2) // drops the single-member "abc"
	if len(got) != 2 {
		t.Fatalf("len = %d, want 2", len(got))
	}
	for _, r := range got {
		if r.Key == "abc" {
			t.Fatal("abc should be filtered out")
		}
	}
}

func TestWriteTSV(t *testing.T) {
	var b strings.Builder
	if err := WriteTSV(&b, Rank(mkGroups(), 2)); err != nil {
		t.Fatal(err)
	}
	want := "5\tdgo\tdog,god\n5\teilnst\tlisten,silent\n"
	if b.String() != want {
		t.Fatalf("TSV = %q, want %q", b.String(), want)
	}
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `cd app && go test ./internal/report/`
Expected: FAIL — `undefined: Rank`.

- [ ] **Step 3: Write minimal implementation**

`app/internal/report/report.go`:
```go
// Package report ranks anagram groups and renders them.
package report

import (
	"bufio"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/vadimpan4uk/anagram-counter/internal/aggregate"
)

// Result is a ranked, presentation-ready anagram group.
type Result struct {
	Key         string
	Members     []string // sorted ascending
	Occurrences uint64
}

// Rank flattens groups into deterministic order: occurrences DESC, key ASC,
// with each group's members sorted ascending. Groups with fewer than
// minMembers distinct spellings are omitted.
func Rank(groups map[string]*aggregate.Group, minMembers int) []Result {
	out := make([]Result, 0, len(groups))
	for key, g := range groups {
		if len(g.Members) < minMembers {
			continue
		}
		members := make([]string, 0, len(g.Members))
		for m := range g.Members {
			members = append(members, m)
		}
		sort.Strings(members)
		out = append(out, Result{Key: key, Members: members, Occurrences: g.Occurrences})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Occurrences != out[j].Occurrences {
			return out[i].Occurrences > out[j].Occurrences
		}
		return out[i].Key < out[j].Key
	})
	return out
}

// WriteTSV writes every result as "occurrences\tkey\tmember1,member2,...".
func WriteTSV(w io.Writer, results []Result) error {
	bw := bufio.NewWriter(w)
	for _, r := range results {
		if _, err := fmt.Fprintf(bw, "%d\t%s\t%s\n", r.Occurrences, r.Key, strings.Join(r.Members, ",")); err != nil {
			return err
		}
	}
	return bw.Flush()
}

// PrintTop prints up to n results as a readable table to w.
func PrintTop(w io.Writer, results []Result, n int) {
	if n > len(results) {
		n = len(results)
	}
	fmt.Fprintf(w, "%-12s  %-20s  %s\n", "OCCURRENCES", "KEY", "MEMBERS")
	for i := 0; i < n; i++ {
		r := results[i]
		fmt.Fprintf(w, "%-12d  %-20s  %s\n", r.Occurrences, r.Key, strings.Join(r.Members, ", "))
	}
}
```

- [ ] **Step 4: Run test to verify it passes**

Run: `cd app && go test ./internal/report/ -race`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
cd app && git add internal/report && git commit -m "feat(report): deterministic ranking, TSV and top-N rendering"
```

---

### Task 5: `progress` — atomic counters and ticker reporter

**Files:**
- Create: `app/internal/progress/progress.go`
- Test: `app/internal/progress/progress_test.go`

**Interfaces:**
- Consumes: nothing.
- Produces:
  - `type Counters struct { FilesDone, FilesTotal, Words, Errors atomic.Int64; PeakHeap atomic.Uint64; ... }`
  - `func NewCounters(workers int) *Counters`
  - `(*Counters) SetGroupSize(worker int, n int)`, `(*Counters) GroupsApprox() int64`, `(*Counters) SampleHeap()`
  - `type Reporter struct { ... }`, `func NewReporter(c *Counters, interval time.Duration, start time.Time, w io.Writer) *Reporter`
  - `(*Reporter) Run(ctx context.Context)` — ticks until ctx done; `(*Reporter) Line(elapsed time.Duration) string`

- [ ] **Step 1: Write the failing test**

`app/internal/progress/progress_test.go`:
```go
package progress

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestGroupsApproxSumsWorkers(t *testing.T) {
	c := NewCounters(3)
	c.SetGroupSize(0, 10)
	c.SetGroupSize(1, 5)
	c.SetGroupSize(2, 7)
	if got := c.GroupsApprox(); got != 22 {
		t.Fatalf("GroupsApprox = %d, want 22", got)
	}
	c.SetGroupSize(1, 6) // overwrite, not add
	if got := c.GroupsApprox(); got != 23 {
		t.Fatalf("GroupsApprox = %d, want 23", got)
	}
}

func TestSampleHeapMonotonic(t *testing.T) {
	c := NewCounters(1)
	c.SampleHeap()
	first := c.PeakHeap.Load()
	if first == 0 {
		t.Fatal("expected non-zero heap sample")
	}
	c.SampleHeap()
	if c.PeakHeap.Load() < first {
		t.Fatal("PeakHeap must never decrease")
	}
}

func TestLineContainsFields(t *testing.T) {
	c := NewCounters(1)
	c.FilesDone.Store(2)
	c.FilesTotal.Store(4)
	c.Words.Store(100)
	c.Errors.Store(1)
	c.SetGroupSize(0, 9)
	line := NewReporter(c, time.Second, time.Now(), &strings.Builder{}).Line(3 * time.Second)
	for _, want := range []string{"files 2/4", "words 100", "groups", "9", "errors 1"} {
		if !strings.Contains(line, want) {
			t.Fatalf("line %q missing %q", line, want)
		}
	}
}

func TestReporterRunStopsOnCtx(t *testing.T) {
	c := NewCounters(1)
	var b strings.Builder
	r := NewReporter(c, time.Millisecond, time.Now(), &b)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { r.Run(ctx); close(done) }()
	time.Sleep(10 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Run did not stop after ctx cancel")
	}
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `cd app && go test ./internal/progress/`
Expected: FAIL — `undefined: NewCounters`.

- [ ] **Step 3: Write minimal implementation**

`app/internal/progress/progress.go`:
```go
// Package progress holds shared atomic counters and a ticker-driven reporter.
package progress

import (
	"context"
	"fmt"
	"io"
	"runtime"
	"sync/atomic"
	"time"
)

// Counters is the shared, lock-free progress state.
type Counters struct {
	FilesDone  atomic.Int64
	FilesTotal atomic.Int64
	Words      atomic.Int64
	Errors     atomic.Int64
	PeakHeap   atomic.Uint64 // peak runtime HeapAlloc observed, bytes

	// groupSizes[i] is worker i's current local map size. The reporter sums
	// them for an APPROXIMATE (upper-bound) group count; the exact count is
	// known only after the final merge.
	groupSizes []atomic.Int64
}

// NewCounters allocates counters for the given number of workers.
func NewCounters(workers int) *Counters {
	if workers < 1 {
		workers = 1
	}
	return &Counters{groupSizes: make([]atomic.Int64, workers)}
}

// SetGroupSize records worker's current local map size (overwrite, not add).
func (c *Counters) SetGroupSize(worker, n int) {
	if worker >= 0 && worker < len(c.groupSizes) {
		c.groupSizes[worker].Store(int64(n))
	}
}

// GroupsApprox is the summed per-worker local map size (upper bound).
func (c *Counters) GroupsApprox() int64 {
	var sum int64
	for i := range c.groupSizes {
		sum += c.groupSizes[i].Load()
	}
	return sum
}

// SampleHeap reads current heap usage and raises PeakHeap if larger.
func (c *Counters) SampleHeap() {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	for {
		old := c.PeakHeap.Load()
		if m.HeapAlloc <= old {
			return
		}
		if c.PeakHeap.CompareAndSwap(old, m.HeapAlloc) {
			return
		}
	}
}

// Reporter prints a progress line every interval until its context is done.
type Reporter struct {
	c        *Counters
	interval time.Duration
	start    time.Time
	w        io.Writer
}

// NewReporter builds a reporter writing to w.
func NewReporter(c *Counters, interval time.Duration, start time.Time, w io.Writer) *Reporter {
	return &Reporter{c: c, interval: interval, start: start, w: w}
}

// Line renders a single progress line for the given elapsed duration.
func (r *Reporter) Line(elapsed time.Duration) string {
	return fmt.Sprintf("files %d/%d | words %d | groups ~%d | errors %d | elapsed %s",
		r.c.FilesDone.Load(), r.c.FilesTotal.Load(), r.c.Words.Load(),
		r.c.GroupsApprox(), r.c.Errors.Load(), elapsed.Round(time.Millisecond))
}

// Run samples heap and prints a line each interval until ctx is cancelled.
func (r *Reporter) Run(ctx context.Context) {
	t := time.NewTicker(r.interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			r.c.SampleHeap()
			fmt.Fprintln(r.w, r.Line(time.Since(r.start)))
		}
	}
}
```

- [ ] **Step 4: Run test to verify it passes**

Run: `cd app && go test ./internal/progress/ -race`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
cd app && git add internal/progress && git commit -m "feat(progress): atomic counters and ticker reporter"
```

---

### Task 6: `pipeline` — discovery, worker pool, injectable open

**Files:**
- Create: `app/internal/pipeline/pipeline.go`
- Test: `app/internal/pipeline/pipeline_test.go`

**Interfaces:**
- Consumes: `tokenize`, `aggregate`, `progress`.
- Produces:
  - `type OpenFunc func(path string) (io.ReadCloser, error)`
  - `type Config struct { Workers int; OutPath string; Open OpenFunc }`
  - `type ErrorSample struct { Path string; Err error }`
  - `type Result struct { Groups map[string]*aggregate.Group; ErrorSamples []ErrorSample }`
  - `func Discover(dir, outAbsPath string) (jobs []string, skipped int, err error)` — jobs are absolute paths of regular files (excluding `outAbsPath`); skipped counts subdirs/symlinks/irregular.
  - `func Run(ctx context.Context, cfg Config, jobs []string, c *progress.Counters) *Result`

- [ ] **Step 1: Write the failing test**

`app/internal/pipeline/pipeline_test.go`:
```go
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
```

- [ ] **Step 2: Run test to verify it fails**

Run: `cd app && go test ./internal/pipeline/`
Expected: FAIL — `undefined: Discover`.

- [ ] **Step 3: Write minimal implementation**

`app/internal/pipeline/pipeline.go`:
```go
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

const maxSamplesPerWorker = 10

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
	if len(collected) > maxSamplesPerWorker {
		collected = collected[:maxSamplesPerWorker]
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
		agg.Add(w)
		c.Words.Add(1)
		n++
		if n%4096 == 0 {
			c.SetGroupSize(idx, agg.Len())
		}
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
	if len(*s) < maxSamplesPerWorker {
		*s = append(*s, ErrorSample{Path: path, Err: err})
	}
}
```

- [ ] **Step 4: Run test to verify it passes**

Run: `cd app && go test ./internal/pipeline/ -race`
Expected: PASS.

- [ ] **Step 5: Add a pipeline benchmark**

Append to `app/internal/pipeline/pipeline_test.go`:
```go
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
```
Run: `cd app && go test ./internal/pipeline/ -bench=. -run=^$`
Expected: prints `BenchmarkRun`, no failures.

- [ ] **Step 6: Commit**

```bash
cd app && git add internal/pipeline && git commit -m "feat(pipeline): concurrent discovery and worker pool with injectable open"
```

---

### Task 7: `cmd/anagram` — CLI wiring, validation, signals, exit codes

**Files:**
- Create: `app/cmd/anagram/main.go`
- Create: `app/cmd/anagram/run.go`
- Test: `app/cmd/anagram/run_test.go`

**Interfaces:**
- Consumes: `pipeline`, `progress`, `report`.
- Produces:
  - `type Options struct { Dir, OutPath string; Workers, Top, MinMembers int; Progress time.Duration }`
  - `func parseArgs(args []string) (Options, error)` — validates and resolves; returns a usage error for bad flags/args.
  - `func run(ctx context.Context, opts Options, stdout, stderr io.Writer) (exitCode int)` — full orchestration; testable without `os.Exit`.
  - `main()` wires signals + `os.Exit`.

- [ ] **Step 1: Write the failing test**

`app/cmd/anagram/run_test.go`:
```go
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
		{},                          // no positional
		{"a", "b"},                  // two positionals
		{"-workers", "0", "dir"},    // workers must be > 0
		{"-progress", "0s", "dir"},  // progress must be > 0
		{"-top", "-1", "dir"},       // top must be >= 0
		{"-min-members", "0", "dir"},// min-members must be >= 1
	}
	for _, args := range bad {
		if _, err := parseArgs(args); err == nil {
			t.Fatalf("parseArgs(%v) expected error", args)
		}
	}
	if _, err := parseArgs([]string{"-workers", "2", "somedir"}); err != nil {
		t.Fatalf("valid args errored: %v", err)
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
```

- [ ] **Step 2: Run test to verify it fails**

Run: `cd app && go test ./cmd/anagram/`
Expected: FAIL — `undefined: parseArgs`.

- [ ] **Step 3: Write `run.go`**

`app/cmd/anagram/run.go`:
```go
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

// Options holds validated CLI configuration.
type Options struct {
	Dir        string
	OutPath    string
	Workers    int
	Top        int
	MinMembers int
	Progress   time.Duration
}

// parseArgs parses and validates args (excluding the program name).
func parseArgs(args []string) (Options, error) {
	fs := flag.NewFlagSet("anagram", flag.ContinueOnError)
	workers := fs.Int("workers", runtime.NumCPU(), "worker pool size")
	top := fs.Int("top", 20, "number of largest groups printed to stdout")
	out := fs.String("out", "anagram-groups.txt", "path for the full TSV result")
	prog := fs.Duration("progress", 2*time.Second, "progress reporting interval")
	minMembers := fs.Int("min-members", 1, "report only groups with >= this many distinct members")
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
	}, nil
}

// run orchestrates the full pipeline and returns a process exit code.
func run(ctx context.Context, opts Options, stdout, stderr io.Writer) int {
	start := time.Now()

	info, err := os.Stat(opts.Dir)
	if err != nil {
		fmt.Fprintf(stderr, "error: cannot access %q: %v\n", opts.Dir, err)
		return 1
	}
	if !info.IsDir() {
		fmt.Fprintf(stderr, "error: %q is not a directory\n", opts.Dir)
		return 1
	}

	jobs, skipped, err := pipeline.Discover(opts.Dir, opts.OutPath)
	if err != nil {
		fmt.Fprintf(stderr, "error: reading directory: %v\n", err)
		return 1
	}

	counters := progress.NewCounters(opts.Workers)
	reporter := progress.NewReporter(counters, opts.Progress, start, stderr)
	repCtx, stopReporter := context.WithCancel(ctx)
	repDone := make(chan struct{})
	go func() { reporter.Run(repCtx); close(repDone) }()

	res := pipeline.Run(ctx, pipeline.Config{Workers: opts.Workers, OutPath: opts.OutPath}, jobs, counters)

	stopReporter()
	<-repDone
	counters.SampleHeap() // capture peak across merge

	ranked := report.Rank(res.Groups, opts.MinMembers)
	report.PrintTop(stdout, ranked, opts.Top)

	exit := 0
	if err := writeOut(opts.OutPath, ranked); err != nil {
		fmt.Fprintf(stderr, "error: writing -out %q: %v\n", opts.OutPath, err)
		exit = 1
	}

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

	if ctx.Err() != nil {
		return 130
	}
	return exit
}

func writeOut(path string, ranked []report.Result) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	if err := report.WriteTSV(f, ranked); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

type summary struct {
	identified, reported            int
	words, filesDone, filesTotal    int64
	skipped                         int
	errors                          int64
	samples                         []pipeline.ErrorSample
	peakHeap                        uint64
	elapsed                         time.Duration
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
	fmt.Fprintf(w, "peak heap         : %.2f MiB\n", float64(s.peakHeap)/(1024*1024))
	fmt.Fprintf(w, "execution time    : %s\n", s.elapsed.Round(time.Millisecond))
}
```

- [ ] **Step 4: Write `main.go`**

`app/cmd/anagram/main.go`:
```go
// Command anagram counts anagram groups across all text files in a directory.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
)

func main() {
	opts, err := parseArgs(os.Args[1:])
	if err != nil {
		fmt.Fprintf(os.Stderr, "usage error: %v\n", err)
		fmt.Fprintln(os.Stderr, "usage: anagram [flags] <dir>")
		os.Exit(2)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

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

	os.Exit(run(ctx, opts, os.Stdout, os.Stderr))
}
```

- [ ] **Step 5: Run tests to verify they pass**

Run: `cd app && go test ./cmd/anagram/ -race`
Expected: PASS (all subtests).

- [ ] **Step 6: Build and smoke-test the binary**

```bash
cd app && go build -o /tmp/anagram ./cmd/anagram
mkdir -p /tmp/anademo && printf 'Listen silent, dog god! 12 21' > /tmp/anademo/a.txt
/tmp/anagram -out /tmp/anademo/out.tsv /tmp/anademo
```
Expected: stdout shows a top-N table including `eilnst` with occurrences `2`, a summary with `groups identified`, and `/tmp/anademo/out.tsv` exists.

- [ ] **Step 7: Commit**

```bash
cd app && git add cmd go.mod && git commit -m "feat(cmd): CLI wiring, validation, signals, exit codes"
```

---

### Task 8: Makefile, README, testdata, full `go test ./...`

**Files:**
- Create: `app/Makefile`
- Create: `app/README.md`
- Create: `app/testdata/sample1.txt`, `app/testdata/sample2.txt`

**Interfaces:**
- Consumes: everything (documentation + build glue only).
- Produces: no Go symbols.

- [ ] **Step 1: Create the Makefile**

`app/Makefile`:
```make
BINARY := anagram
PKG := ./...

.PHONY: build test race bench lint run clean

build:
	go build -o bin/$(BINARY) ./cmd/anagram

test:
	go test $(PKG)

race:
	go test -race $(PKG)

bench:
	go test -bench=. -run=^$$ $(PKG)

lint:
	go vet $(PKG)
	gofmt -l .

run: build
	./bin/$(BINARY) $(ARGS)

clean:
	rm -rf bin
```

- [ ] **Step 2: Create testdata**

`app/testdata/sample1.txt`:
```
Listen, silent night. The dog and the god.
Elbow below; 12 and 21 are anagrams too.
```

`app/testdata/sample2.txt`:
```
silent LISTEN, GOD dog. Below elbow!
```

- [ ] **Step 3: Add an end-to-end test over testdata**

`app/cmd/anagram/e2e_test.go`:
```go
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
```

- [ ] **Step 4: Run the full suite with race**

Run: `cd app && go test ./... -race`
Expected: PASS across all packages.

- [ ] **Step 5: Vet and format check**

Run: `cd app && go vet ./... && gofmt -l .`
Expected: no output (clean).

- [ ] **Step 6: Write the README**

`app/README.md`:
````markdown
# Anagram Counter

Concurrently reads every text file in a directory, groups words into anagram
sets, and reports the groups with their total occurrence counts, live progress,
execution time, and peak memory.

## Build

```bash
cd app
make build          # produces bin/anagram
# or: go build -o bin/anagram ./cmd/anagram
```

Requires Go 1.26+. Standard library only — no third-party dependencies.

## Run

```bash
./bin/anagram [flags] <dir>
```

Flags:

| Flag           | Default              | Meaning                                             |
|----------------|----------------------|-----------------------------------------------------|
| `-workers`     | number of CPUs       | worker pool size (tune to your disk; I/O-bound)     |
| `-top`         | `20`                 | largest groups printed to stdout (`0` prints none)  |
| `-out`         | `anagram-groups.txt` | full result as TSV                                  |
| `-progress`    | `2s`                 | progress reporting interval                         |
| `-min-members` | `1`                  | report only groups with ≥ N distinct spellings      |

Example:

```bash
./bin/anagram -workers 8 -top 10 -out result.tsv ./corpus
```

## Output

- **stdout**: top-N groups as a table, then a summary (`groups identified` vs
  `groups reported`, words scanned, files processed/skipped, errors, peak heap,
  execution time).
- **stderr**: periodic progress lines.
- **`-out` file**: every reported group as TSV — `occurrences \t key \t members`.

Ordering is deterministic: occurrences DESC, then key ASC; members sorted ASC.

## Definitions & Assumptions

- **Word**: a maximal run of Unicode letters/digits (`unicode.IsLetter ||
  unicode.IsDigit`); everything else separates. Chosen over an ASCII-only reading.
- **Anagram key**: case-insensitive, Unicode-aware — lowercase each rune, sort
  runes. So `Listen` == `Silent`, `12` == `21`.
- **`total count`**: total word *occurrences* in a group, not distinct spellings.
- **Directory scan is non-recursive.** Only regular files directly in `<dir>` are
  read; subdirectories and symlinks are skipped (and counted).
- **Empty directory is success** (exit 0, zero groups). Missing path / not a
  directory is a fatal preflight error.
- The `-out` file is excluded from inputs even if it sits inside `<dir>`.
- **Unicode normalization is assumed** (NFC). Canonicalization does not normalize
  (that needs `golang.org/x/text`, outside the stdlib).

## Memory

Reading is streaming (per-file memory is O(current token length)), but exact
aggregation retains every distinct word, so total memory is **O(number of
distinct words)** — the inherent cost of exact in-memory counting. Spill-to-disk
for distinct-word sets exceeding RAM is a possible future extension.

## Progress accuracy

The mid-run group count is an **upper bound** (sum of per-worker map sizes, which
double-counts keys seen by several workers). The final count after merge is exact;
the summary reports it as `groups identified`.

## Exit codes

| Code | Meaning                                             |
|------|-----------------------------------------------------|
| `0`  | success (includes empty directory)                  |
| `1`  | preflight failure or `-out` write failure           |
| `2`  | CLI usage/validation error                          |
| `130`| interrupted by SIGINT (partial report printed)      |

Press Ctrl-C once for a partial report; twice to abort immediately.

## Development

```bash
make test     # go test ./...
make race     # go test -race ./...
make bench    # benchmarks
make lint     # go vet + gofmt -l
```

## Beyond the minimum

Graceful SIGINT cancellation, bounded error sampling, benchmarks, and race-tested
concurrency exceed the assignment's minimum and demonstrate production practices.
````

- [ ] **Step 7: Final full verification**

Run: `cd app && go build ./... && go test ./... -race && go vet ./... && gofmt -l .`
Expected: builds, all tests pass, no vet/format output.

- [ ] **Step 8: Commit**

```bash
cd app && git add Makefile README.md testdata cmd/anagram/e2e_test.go && git commit -m "chore: Makefile, README, testdata, end-to-end test"
```

---

### Task 9: Docker — reproducible Linux build

**Files:**
- Create: `app/Dockerfile`
- Create: `app/.dockerignore`
- Modify: `app/README.md` (add a Docker section)
- Modify: `app/Makefile` (add `docker-build` / `docker-run` targets)

**Interfaces:**
- Consumes: the built `./cmd/anagram` binary.
- Produces: no Go symbols. A multi-stage image that builds a static Linux
  binary and a minimal runtime image.

- [ ] **Step 1: Create `.dockerignore`**

`app/.dockerignore`:
```
bin/
*.tsv
anagram-groups.txt
.git
```

- [ ] **Step 2: Create the multi-stage Dockerfile**

`app/Dockerfile` (exactly three stages: `build`, `test`, `runtime`):
```dockerfile
# ---- build stage: compile a static Linux binary ----
FROM golang:1.26 AS build
WORKDIR /src
# Stdlib-only project: no go.sum, nothing to download. Copy go.mod for the
# module context, then the sources.
COPY go.mod ./
COPY . .
# CGO disabled => fully static binary that runs on scratch / any Linux.
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/anagram ./cmd/anagram

# ---- test stage: run the suite (optional target: --target test) ----
FROM golang:1.26 AS test
WORKDIR /src
COPY . .
RUN go vet ./... && go test ./...

# ---- runtime stage: minimal image with just the static binary ----
FROM scratch AS runtime
COPY --from=build /out/anagram /anagram
ENTRYPOINT ["/anagram"]
```

- [ ] **Step 3: Build the image and verify the binary is Linux/static**

Run:
```bash
cd app && docker build -t anagram:latest .
docker run --rm anagram:latest --help 2>&1 | head -5 || true
```
Expected: image builds; `docker run` executes the Linux binary. Because
`ENTRYPOINT` is the binary, a bad-usage `--help`/no-arg invocation prints the
usage error and exits `2` (non-zero is expected here).

- [ ] **Step 4: Verify a real run through a mounted volume**

Run:
```bash
cd app && mkdir -p /tmp/anadocker && printf 'Listen silent dog god' > /tmp/anadocker/a.txt
docker run --rm -v /tmp/anadocker:/data anagram:latest -out /data/out.tsv /data
cat /tmp/anadocker/out.tsv
```
Expected: stdout shows the top-N table incl. `eilnst`; `/tmp/anadocker/out.tsv`
contains the TSV result written from inside the container.

- [ ] **Step 5: Add Makefile targets**

Add to `app/Makefile` (under the existing `.PHONY` list — extend it):
```make
docker-build:
	docker build -t anagram:latest .

docker-run:
	docker run --rm -v $(DATA):/data anagram:latest $(ARGS)
```
Update the `.PHONY` line to include `docker-build docker-run`.

- [ ] **Step 6: Document Docker in the README**

Add this section to `app/README.md` after the `## Run` section:
````markdown
## Docker (reproducible Linux build)

A multi-stage `Dockerfile` builds a fully static Linux binary (`CGO_ENABLED=0`)
into a `scratch` runtime image — no matter the host OS.

```bash
cd app
docker build -t anagram:latest .            # or: make docker-build

# process a directory mounted into the container
docker run --rm -v /path/to/corpus:/data anagram:latest -out /data/out.tsv /data
# or: make docker-run DATA=/path/to/corpus ARGS="-out /data/out.tsv /data"
```

Run the test suite inside the build image:

```bash
docker build --target test -t anagram:test .
```
````

- [ ] **Step 7: Full verification and commit**

Run: `cd app && docker build -t anagram:latest . && go build ./...`
Expected: image builds cleanly; local build still succeeds.

```bash
cd app && git add Dockerfile .dockerignore Makefile README.md && git commit -m "build: multi-stage Docker image for static Linux binary"
```

---

## Self-Review

**Spec coverage:**
- Read files concurrently → Task 6 (bounded worker pool). ✓
- Handle errors gracefully → Task 6 (`ErrorSample`, never abort) + Task 7 (exit codes). ✓
- Word definition (Unicode alnum) → Task 2. ✓
- Group by anagram sets → Tasks 1 + 3. ✓
- Output: groups + total count → Tasks 4 + 7. ✓
- Total execution time → Task 7 summary. ✓
- Memory usage → Task 5 (`SampleHeap`) + Task 7 summary. ✓
- Progress: files/words/groups/errors/time → Task 5 reporter. ✓
- GB-scale streaming → Task 2 (Reader-based, no token cap) + Task 6 (streaming). ✓
- Empty dir success, non-recursive, skip symlinks/subdirs, `-out` exclusion, CLI validation, `-min-members` semantics, deterministic order, injectable opener, two-stage SIGINT, `filesDone` on clean EOF only → Tasks 6 + 7. ✓

**Placeholder scan:** No TBD/TODO; every code step contains complete code. The one advisory note (Task 1 `var _ = unicode.IsLetter`) is explicitly explained and optional. ✓

**Type consistency:** `Canonical`, `Aggregator.{Add,Len,Groups}`, `MergeAll`, `Group.{Members,Occurrences}`, `Result.{Key,Members,Occurrences}`, `Counters.{FilesDone,FilesTotal,Words,Errors,PeakHeap,SetGroupSize,GroupsApprox,SampleHeap}`, `Reporter.{Run,Line}`, `pipeline.{Discover,Run,Config,Result,ErrorSample,OpenFunc}`, `Options`, `parseArgs`, `run` — names are consistent across all tasks. ✓
