# Architecture

Anagram Counter reads every text file in a directory, groups words into anagram
sets, and reports the groups with their total occurrence counts — designed to
stay correct and fast from a few hundred MB up to several GB of input.

This document explains how the program is put together and why. For usage see
[`app/README.md`](../app/README.md); for the build/test journey see
[`DEVELOPMENT.md`](DEVELOPMENT.md).

## Package layout

Each package has a single responsibility and a small, independently testable
surface. Dependencies point one way (arrows), so every unit can be reasoned about
and tested in isolation.

```
cmd/anagram ──> pipeline ──> tokenize
     │             ├───────> aggregate ──> anagram
     │             └───────> progress
     └───────────> report ──> aggregate
```

| Package            | Responsibility                                                        |
|--------------------|-----------------------------------------------------------------------|
| `internal/anagram` | `Canonical(word)` — the case-insensitive, rune-sorted anagram key.    |
| `internal/tokenize`| Streaming word extraction from an `io.Reader` (no maximum token size).|
| `internal/aggregate`| Anagram groups; per-worker maps; merge-into-largest.                 |
| `internal/report`  | Deterministic ranking, TSV output, top-N table.                       |
| `internal/progress`| Lock-free atomic counters and a ticker-driven progress reporter.      |
| `internal/pipeline`| File discovery, chunk planning, the bounded worker pool.              |
| `cmd/anagram`      | CLI parsing/validation, signal handling, exit codes, wiring.          |

## Data flow

```
discover files ─> plan chunks ─> [worker 1..N]  each: stream → tokenize → canonicalize → local map
                                       │  atomic counters: filesDone, words, errors, groupSizes, peakHeap
                                       ▼
                                progress reporter (every -progress) → stderr line
workers drain ─> merge local maps (into the largest) ─> rank ─> top-N to stdout + full TSV to -out
```

## Concurrency model

The core scaling story is *reading and aggregating in parallel without lock
contention on the hot path*.

- **Bounded worker pool.** `N` workers (default `runtime.NumCPU`, override
  `-workers`) pull work from a channel. "Read all files concurrently" is met by a
  bounded pool rather than one goroutine per file, which degrades on directories
  with very many files. The workload is largely I/O-bound, so `-workers` is
  exposed for tuning to the disk.
- **Worker-local aggregation.** Each worker owns a private `map[key]*Group`, so
  the per-word path takes **no locks**. Workers touch shared state only through
  atomic counters.
- **Merge into the largest.** After the pool drains, the `N` local maps are merged
  into the *largest* of them (not a fresh map) to minimise allocation and the
  transient memory peak. Merge cost is proportional to the number of distinct
  keys, done once.
- **Parallel chunked reading.** A file larger than `-chunk-mb` (default 32 MiB) is
  split into byte-range chunks that the same pool reads in parallel, so a single
  multi-GB file uses every core instead of one. Split points are snapped forward
  to a word separator (see below) so no word straddles a boundary — output is
  byte-identical to whole-file reading. A word longer than a chunk simply yields
  one larger chunk, preserving the "no maximum token size" guarantee. Chunking
  needs a seekable file (`*os.File`); non-seekable inputs are read whole.
- **Cancellation.** A root `context.Context` is cancelled on `SIGINT`; workers
  stop at the next word/file boundary and the program reports partial results.

## Key algorithms

- **Canonical key** (`anagram`): lowercase each rune in place (`unicode.ToLower`,
  which is Unicode-aware), sort the runes, and stringify. Two words are anagrams
  iff they share a `Canonical` value: `Listen` = `Silent` → `eilnst`; `12` = `21`.
  Allocation-conscious (one rune slice, one result string per word) because it
  runs once per word on multi-GB inputs.
- **Tokenizer** (`tokenize`): a `bufio.Reader` decodes rune-by-rune, emitting
  maximal runs of `unicode.IsLetter || unicode.IsDigit`; everything else (and any
  invalid UTF-8 byte, decoded as `RuneError`) separates. Constant memory beyond
  the current token and — unlike `bufio.Scanner` — no maximum token size, which
  matters for pathological inputs.
- **Boundary snapping** (`pipeline.nextBoundary`): to split a file safely, each
  chunk boundary is advanced to just past the next *separator rune*. The search is
  rune-aware (resyncing to a rune start via `utf8.RuneStart`), so text separated
  only by non-ASCII characters (an em dash, a non-breaking space) still splits
  into real chunks instead of collapsing to one.

## Memory model

- **Reading is streaming** — no file is loaded whole; per-file working memory is
  O(current token length).
- **Exact aggregation is O(distinct words)** — the result retains every distinct
  surface form and its group. This is the inherent lower bound of *exact*
  in-memory anagram counting and the dominant cost on high-cardinality input.
- **`-count-only`** drops member spellings and keeps only per-group counts, making
  memory **O(number of groups)**. On a 512 MB high-cardinality input this took
  peak heap from ~5.5 GiB to ~79 MiB (~70×) with identical counts — at the cost of
  member lists and the `-min-members > 1` filter (which needs them).
- **`-mem-limit-mb`** applies `debug.SetMemoryLimit` (soft, GC-enforced). It bounds
  transient/overhead memory and makes the process a good container citizen, but it
  cannot evict the live working set — pair it with a hard cgroup limit and/or
  `-count-only`. Exact spill-to-disk for unbounded cardinality is future work.

## Output and determinism

- **stdout** carries the required result: the top-N groups as a table, then a
  summary (`groups identified` vs `groups reported`, words, files processed/
  skipped, errors, peak heap, execution time). `-top` bounds the table purely for
  readability when there are millions of groups.
- **`-out`** receives the complete result as TSV: `occurrences \t key \t members`.
- **Ordering is fully deterministic**: groups by occurrences DESC then key ASC;
  members lexicographic ASC. Output is independent of map-iteration order and of
  how files were chunked.

## Error handling and resilience

- **Isolated per-file failures.** An unreadable/permission-denied file increments
  an error counter and is sampled (bounded) into the summary; it never aborts the
  run. Errors are attributed **per file, not per chunk** — a file split into many
  failing chunks counts once.
- **Panic recovery.** A panic while processing one chunk is recovered, recorded as
  that file's error, and the run continues — one bad chunk cannot crash the job.
- **Graceful shutdown.** The first `Ctrl-C` cancels the context, drains to a
  partial report, and exits `130`; a second aborts immediately. Words already
  scanned remain in the partial result.
- **Exit codes.** `0` success (incl. empty directory); `1` preflight or `-out`
  write failure; `2` CLI usage/validation; `130` interrupted.

## Assumptions and scope

- **Word** = a maximal run of Unicode alphanumerics; the assignment's
  "alphanumeric" is read in its Unicode sense (over an ASCII-only reading).
- **Anagram key** is case-insensitive and Unicode-aware.
- **`total count`** = total word occurrences in a group, not distinct spellings.
- **Directory scan is non-recursive**; subdirectories and symlinks are skipped and
  counted. The `-out` file is excluded from inputs even if it sits in the input
  directory.
- **Empty directory is success** (exit 0, zero groups).
- **Unicode normalization is assumed** (NFC): canonicalization does not normalize,
  which would require `golang.org/x/text` (outside the standard library — the
  project has zero third-party dependencies).

## Notable trade-offs

- **Zero dependencies (stdlib only).** No `go.sum`, trivial to build/vet/audit,
  and a fully static container image. `flag` over a CLI framework is deliberate for
  a single-command tool.
- **Exact, in-memory.** Chosen for simplicity and correctness. The escape hatch for
  cardinality beyond RAM is `-count-only` today and spill-to-disk as future work.
- **Progress group count is an upper bound** mid-run (summed per-worker sizes,
  which double-count keys seen by several workers); the final count after merge is
  exact. This is stated in the output rather than faked.
