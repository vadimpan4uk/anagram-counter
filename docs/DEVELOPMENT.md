# Development & Testing

How the project was built and how it is verified. The work was **spec-first and
test-driven**: agree on a design, then implement package by package with a failing
test before each piece, keeping the suite green and the `main` branch releasable
throughout. Larger capabilities were added as separate, reviewed increments.

## How it progressed (step by step)

### 1. Design & spec
Pinned the ambiguous decisions up front, because they define correctness:
- word = Unicode alphanumeric run; canonical key = lowercase + rune-sort
  (case-insensitive, `Listen` = `Silent`);
- `total count` = occurrences (not distinct spellings);
- non-recursive scan; empty directory is success; exclude the `-out` file;
- exact in-memory aggregation, memory O(distinct words) — stated honestly, not
  hidden behind a bounded-memory claim.

Chose the shape: **streaming reads + bounded worker pool + worker-local maps +
merge**, so nothing loads a whole file and the hot path takes no locks.

### 2. Core packages, test-first
Built bottom-up, each package RED → GREEN → committed, every step run under the
race detector:
`anagram` (canonical key) → `tokenize` (streaming tokenizer, no token cap) →
`aggregate` (groups + merge-into-largest) → `report` (deterministic ranking, TSV,
top-N) → `progress` (atomic counters + ticker reporter) → `pipeline` (discovery +
worker pool) → `cmd/anagram` (CLI validation, signals, exit codes).

### 3. Packaging
Multi-stage `Dockerfile` producing a fully static Linux binary (`CGO_ENABLED=0`)
on a `scratch` image, plus a `Makefile`, an end-to-end test over `testdata/`, and
the README.

### 4. First review pass
A close read of the whole branch surfaced real issues, each fixed with a test:
the mid-run group count wasn't a true upper bound (published too coarsely); peak
heap was sampled before the report phase (the true peak); canonical allocated more
than needed (184 B/5 allocs → 24 B/1 alloc); the merge-into-largest test didn't
actually exercise "largest"; `make lint` didn't fail on bad formatting; and a few
promised tests (invalid UTF-8, mid-read error, symlink skip) were missing.

### 5. Parallel chunked reading
Benchmarking a single large file showed it was pinned to one core. Added
byte-range chunking so one file is read across all workers, with split points
snapped to word boundaries (rune-aware) so results stay byte-identical. Error
accounting was kept **per file** (not per chunk) via a shared `fileState`, and the
per-word shared counter was replaced with batched folds to remove cache-line
contention. Result: **~7× on a 2 GB single file** (34.9 s → 4.9 s, 14 cores),
identical output.

### 6. Memory controls
Added `-count-only` (retain only counts → memory O(groups); **~70× less heap** on
high-cardinality input) and `-mem-limit-mb` (soft `GOMEMLIMIT`), with the honest
caveat that a soft limit bounds overhead, not the live working set.

### 7. Tooling
`golangci-lint` (standard set + revive/gocritic/misspell/errorlint/… ) — fixed all
findings it raised, including a genuine `os.Exit`-after-`defer` bug. GitHub Actions
CI runs lint, the `-race` suite, and a static Linux build on every push/PR.

### 8. Resilience & cleanup
Per-chunk **panic recovery** (a panic becomes a file error, the run survives);
extracted **named constants** for exit codes, buffer sizes, MiB, and formats
(replacing raw `0x80/0xC0` UTF-8 checks with `utf8.RuneStart`); and **fuzzing** of
the canonical key and tokenizer.

## How it is tested

The goal throughout is **evidence over assertion**: every claim is backed by a
command whose output was checked.

- **Test-driven, package-scoped.** A failing test precedes each implementation
  step; tests are table-driven and cover edge cases (empty, punctuation, UTF-8,
  digits, huge tokens, …).
- **Race detector everywhere.** `go test -race ./...` is the default gate; the
  concurrency-sensitive packages are also run with `-count` to shake out
  scheduling-dependent races.
- **Property tests.** Chunked reading is verified against whole-file reading across
  many chunk sizes (1..1000), including boundaries inside multibyte runes, words
  longer than a chunk, and Unicode-only separators — the token multiset must match
  exactly.
- **Fuzzing.** `FuzzCanonical` (sorted / idempotent / permutation-invariant, never
  panics) and `FuzzTokenizer` (word-runes only, independent of read chunking, a
  fixed point) each ran for millions of executions with no failures. Seed corpora
  also run as part of `go test`. Run more with `make fuzz FUZZTIME=1m`.
- **Deterministic failure injection.** The pipeline takes an injectable file-open
  function, so error, mid-read-failure, cancellation, and panic paths are tested
  deterministically and root-safe — without relying on `chmod`.
- **End-to-end.** `cmd/anagram` runs over `testdata/` asserting real output and the
  `-min-members` filter.
- **Benchmarks.** `make bench` covers the canonical key, tokenizer, and pipeline;
  used to drive the allocation and contention improvements.
- **Large-file, measured.** Validated on generated 1–2 GB inputs (low- and
  high-cardinality) with real numbers: the ~7× single-file speedup, the ~70×
  `-count-only` heap reduction, and the O(distinct-words) memory limit (a 512 MB
  high-cardinality input peaks near 6–8 GB — the documented failure mode).
- **Cross-platform.** Developed on macOS, but the target is Linux; the suite and
  lint run in Linux via `docker build --target test`. When a single-file
  Unicode-chunked benchmark failed to scale on macOS, it was isolated to a Darwin
  concurrency artifact (the same content scales as multiple files, and the single
  file scales inside the Linux container) rather than assumed to be a code bug.
- **Lint & CI.** `golangci-lint` clean; CI enforces lint + `-race` + build on
  every change.

## Running it locally

```bash
cd app
make test     # go test ./...
make race     # go test -race ./...
make bench    # benchmarks
make fuzz     # native fuzzing (FUZZTIME overridable)
make lint     # golangci-lint (falls back to go vet + gofmt)
make build    # bin/anagram

# lint + tests in a Linux container:
docker build --target test .
```
