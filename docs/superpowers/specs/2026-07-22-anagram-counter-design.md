# Anagram Counter — Design Specification

**Date:** 2026-07-22
**Status:** Approved for planning
**Language:** Go 1.26 (stdlib only, no third-party dependencies)

## 1. Problem

Process all text files in a directory concurrently, extract words, group them into
anagram sets, and report the groups with their total occurrence counts. Inputs may
range from hundreds of MB to several GB. The program must be correct, performant,
modular, testable, and readable, and must report live progress plus a final summary
with execution time and memory usage.

## 2. Scope & Assumptions

- **Directory traversal is non-recursive.** Only regular files located *directly* in
  the given directory are processed. Subdirectories and symbolic links are skipped
  and counted/logged as skipped, not as errors.
- **Empty directory is a success, not an error.** The program exits `0` with zero
  groups and a normal summary. Missing path or a path that is not a directory is a
  fail-fast preflight error.
- **Word definition (Unicode).** A word is a maximal run of Unicode alphanumeric
  characters: `unicode.IsLetter(r) || unicode.IsDigit(r)`. Everything else is a
  separator. This is an explicit choice over an ASCII-only interpretation; the
  assignment's "alphanumeric" is read in its Unicode sense.
- **Anagram key is case-insensitive and Unicode-aware.** Each rune is lowercased
  (`unicode.ToLower`) and the runes are sorted; the sorted string is the canonical
  key. `Listen`/`Silent` → `eilnst`; `12`/`21` → `12`.
- **`total count` means total word occurrences in the group**, i.e. how many times any
  member word appeared across all files — not the number of distinct member spellings.
  Distinct member spellings are also retained and displayed, but the sort/count metric
  is occurrences.
- **Unicode normalization is assumed.** Canonicalization does not apply NFC/NFD
  normalization (that requires `golang.org/x/text`, outside stdlib). Input is assumed
  to be NFC-normalized; visually identical strings using different code-point
  sequences may key differently. Documented limitation.
- Files do not change during execution (given by the assignment).

## 3. Memory Model (stated honestly)

The program does **not** claim bounded/constant memory. Precisely:

- **File reading is streaming** — no file is ever loaded whole; per-file working memory
  is O(length of the current token).
- **Aggregation is O(number of distinct words)** — the global result must retain every
  distinct surface form and its group. This is the inherent lower bound of exact
  in-memory anagram counting and is the dominant memory cost on large inputs.
- This is deliberately an **exact in-memory aggregation with streaming reads**.
  Spill-to-disk / external aggregation is noted as a possible future extension for
  inputs whose distinct-word set exceeds RAM; it is out of scope here.

## 4. Architecture

Idiomatic Go layout under `app/`, each `internal` package with a single responsibility
and a small, independently testable surface:

```
app/
  cmd/anagram/main.go      # CLI: flag parsing, signal handling, wiring, exit codes
  internal/
    tokenize/              # streaming word extraction from an io.Reader
    anagram/              # Canonical(word) -> key
    aggregate/            # Group type; per-worker map; Merge
    pipeline/             # file discovery, worker pool, fan-in, orchestration
    progress/             # ticker-driven reporter over atomic counters
    report/               # final rendering: top-N stdout + full -out file, timing, mem
  go.mod
  Makefile
  README.md
  testdata/
```

## 5. Concurrency Model

- **Discovery**: list the directory (non-recursive); classify each entry as a regular
  file (job), or skipped (subdir/symlink/irregular). Produce the job list up front so
  progress can show `files X/Y`.
- **Bounded worker pool**: `N` workers (default `runtime.NumCPU()`, override `-workers`)
  consume file paths from a channel. "Read all files concurrently" is satisfied by a
  bounded pool — one goroutine per file is explicitly rejected as it degrades on
  directories with very many files. The workload is largely I/O-bound, so `-workers`
  is exposed to tune to the underlying disk.
- **Worker-local aggregation**: each worker owns a private `map[key]*Group`, so the
  hot per-word path takes **no locks**. Workers update shared state only through atomic
  counters (files done, words scanned, errors, per-worker map size, peak heap).
- **Merge / fan-in**: once all workers finish, merge the `N` local maps into one global
  result. To reduce allocation and peak memory, merge **into the largest local map**
  rather than into a fresh empty map. Merge cost is O(distinct keys), performed once.
- **Cancellation**: a root `context.Context` is cancelled on `SIGINT`; workers stop at
  the next word/file boundary and the program reports partial results and exits.

### Data flow

```
files chan --> [worker 1..N: stream -> tokenize -> canonicalize -> local map]
                     |  atomic counters: filesDone, wordsScanned, errors,
                     |                    localGroupSizes[], peakHeap
                     v
              progress reporter (every -progress) reads counters -> prints line (stderr)
workers done --> merge local maps (into largest) --> global groups --> sort --> report
```

## 6. Key Algorithms

- **Tokenizer** (`tokenize`): wraps an `io.Reader` in a `bufio.Reader` and reads
  rune-by-rune, accumulating a run of `IsLetter||IsDigit` into a reusable buffer and
  emitting it on the first separator. Constant memory beyond the current token, UTF-8
  correct, and — unlike `bufio.Scanner` — has **no maximum token size**, which matters
  for pathological multi-GB inputs. Invalid UTF-8 bytes are treated as separators.
- **Canonical** (`anagram`): lowercase each rune, sort the rune slice, return the
  string. Deterministic and allocation-conscious (single rune slice reused per call
  where practical).
- **Group** (`aggregate`): `{ Members map[string]struct{}; Occurrences uint64 }`.
  `Members` dedups surface spellings; `Occurrences` is the counted metric.

## 7. CLI

```
anagram [flags] <dir>

  -workers int       worker pool size (default: runtime.NumCPU())
  -top int           number of largest groups printed to stdout (default: 20)
  -out string        path for the full TSV result (default: anagram-groups.txt)
  -progress duration progress reporting interval (default: 2s)
  -min-members int   only report groups with at least this many distinct members
                     (default: 1 — shows all groups per the literal requirement;
                      set 2 to list only true anagram collisions)
```

Flags precede the positional `<dir>` (`anagram [flags] <dir>`), the order the stdlib
`flag` package parses naturally.

### CLI validation (fail-fast, non-zero exit before any work)

- exactly **one** positional argument (the directory);
- `-workers > 0` (0/negative would deadlock the pool);
- `-progress > 0` (`time.NewTicker` panics on non-positive durations);
- `-top >= 0` (0 = print no groups to stdout, still write `-out`);
- `-min-members >= 1`.

### `-out` vs. input files

Before building the job list, both the input directory entries and the `-out` path are
resolved to **absolute** paths, and the `-out` file is **excluded** from the inputs.
Otherwise a pre-existing `anagram-groups.txt` sitting in the input directory would be
read back in as input.

## 8. Output

- **Progress** (stderr, every `-progress`):
  `files X/Y | words N | groups ≈G | errors E | elapsed T`.
  The group figure mid-run is an **upper bound** (sum of per-worker map sizes, which
  double-counts keys seen by multiple workers). This is a small, conscious deviation
  from the literal "number of anagram groups"; the README states progress is an upper
  bound and the final count is exact.
- **Final stdout** (the required output): the top-N groups as a readable table, each
  line showing occurrences, the canonical key, and the distinct members. stdout always
  carries the required "groups and their total count"; `-top` bounds it purely for
  practical readability when there are millions of groups.
- **Final file** (`-out`): the complete result as TSV,
  `occurrences \t key \t member1,member2,…`, one group per line.
- **Summary** (stdout): **groups identified** (all distinct keys after merge) and
  **groups reported** (those passing `-min-members`) shown separately so the figure is
  never ambiguous; plus total words, files processed, files skipped, errors, total
  execution time, and peak heap (`runtime.ReadMemStats`, sampled by the reporter —
  reported as peak `HeapAlloc`).

### `-min-members` semantics

The filter is applied **after the full merge**, to both the top-N stdout table and the
`-out` TSV. It never affects the counted occurrences or the "groups identified" figure —
only which groups are *reported*.

### Deterministic ordering

All group output is sorted by **occurrences DESC, then key ASC**; a group's members are
listed **lexicographically**. Ordering is fully deterministic across runs.

## 9. Error Handling

- Per-file failures (permission denied, unreadable, read error mid-file) increment an
  atomic error counter and are added to a **bounded sample** (first K, e.g. 10) for the
  summary; they **never abort the run**. Errors are wrapped with `%w`.
- Preflight fail-fast (non-zero exit) only for: path does not exist, or path is not a
  directory.
- Empty directory and all-files-skipped are success cases.
- **`-out` failures are fatal to the exit code.** A create / write / `Flush` / `Close`
  error on the output file is reported to stderr and causes a **non-zero exit**, even
  though the stdout top-N table may already have been produced. Producing incomplete
  results silently is worse than a visible failure.

### Progress & lifecycle contracts

- **`filesDone` counts only fully-read files.** It is incremented only after a file
  reaches EOF cleanly. A file that errors mid-read is *not* counted as fully processed
  (it counts toward `errors`), yet the words already read from it **remain** in the
  partial result — partial reads are not rolled back.
- **SIGINT is two-stage.** The first `SIGINT` cancels the context, lets the pipeline
  drain to a partial report, and exits with code **130**. A second `SIGINT` exits
  **immediately** without a report. The memory reporter therefore keeps sampling
  through the merge/sort phase (and takes explicit samples at phase boundaries), since
  peak `HeapAlloc` most likely occurs during merge, not during scanning.

## 10. Testing (production-grade)

- **Unit, table-driven, per package**:
  - `anagram`: case-insensitivity, digits, Unicode letters, empty, single rune.
  - `tokenize`: punctuation, multiple separators, UTF-8 multibyte, leading/trailing
    separators, a token far larger than the read buffer, invalid UTF-8.
  - `aggregate`: merge correctness, member dedup, occurrence sums, merge-into-largest.
  - `pipeline`: temp directory with several files (plus a subdirectory/symlink to
    confirm skipping); verifies counts and error handling. The read-error case does
    **not** rely on `chmod` alone — that test passes differently under root. Instead the
    pipeline takes an **injectable file-open function** (default `os.Open`), and the
    test injects an opener/reader that returns a deterministic error, so the
    error-handling path is exercised regardless of the runner's privileges.
- **Benchmarks**: `BenchmarkCanonical`, `BenchmarkTokenize`, `BenchmarkPipeline` over
  generated data.
- **Race**: `go test -race ./...` runs clean.
- **Makefile** targets: `build test race bench lint run`.

## 11. Explicitly Beyond Minimum Requirements (production signal)

SIGINT-driven graceful cancellation, bounded error sampling, benchmarks, and
`-race` testing exceed the assignment's minimum but demonstrate production thinking.
They are called out as such in the README.

## 12. Future Extensions (out of scope)

- Recursive traversal (`-recursive`).
- Spill-to-disk / external aggregation for distinct-word sets exceeding RAM.
- NFC normalization via `golang.org/x/text` for stricter Unicode equality.

## 13. Addendum (2026-07-23): parallel chunked reading — implemented

Sections 4–5 originally treated a file as the unit of parallelism (one worker
per file). This left a single multi-GB file pinned to one core. That has been
extended: a file larger than `-chunk-mb` (default 32 MiB, `0` disables) is split
into byte-range chunks that the same worker pool reads in parallel.

- **Correctness:** split points are snapped forward to the next *word separator*
  via a rune-aware `nextBoundary`, so no word straddles a boundary and output is
  byte-identical to whole-file reading (property-tested across chunk sizes,
  including splits inside multibyte runes, words longer than a chunk, and
  Unicode-only separators). A word longer than a chunk yields one larger chunk,
  preserving the "no maximum token size" guarantee.
- **`FilesDone`/errors stay per-file:** a shared `fileState` tracks a file's
  outstanding chunks; the file counts done only when all chunks finish cleanly,
  and a file that fails is counted as **one** error regardless of how many of its
  chunks fail.
- **Contention:** per-word `Words` increments were replaced with per-worker
  batched folds into the shared atomic, removing cache-line contention that
  capped multi-core scaling.
- **Measured:** 1 GB single file, 14 cores — ~17 s → ~2.8 s (~6×), identical
  results.
- **Limitation:** chunking requires a seekable file (`*os.File`); non-seekable
  inputs are read whole.

## 14. Addendum (2026-07-23): memory controls — implemented

§3 stated the design is exact in-memory aggregation with O(distinct words) memory
and no bounded-memory claim. Two controls now let the operator bound memory:

- **`-count-only`** switches the aggregator to retain only per-group occurrence
  counts (`Group.Members` stays nil), making memory **O(number of groups)** rather
  than O(distinct words). Measured: 512 MB high-cardinality input, peak heap
  ~5.5 GiB → ~79 MiB (~70×), identical counts. Trade-off: no member lists, and
  `-min-members > 1` is rejected (no distinct-member data to filter on).
- **`-mem-limit-mb`** applies `debug.SetMemoryLimit` (soft, GC-enforced). Bounds
  overhead/garbage; it cannot evict the live working set, so on genuine
  over-limit cardinality the GC thrashes rather than freeing — documented, and
  meant to be paired with a hard cgroup limit and/or `-count-only`.

Exact spill-to-disk for unbounded cardinality remains future work.
