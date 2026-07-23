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
| `-chunk-mb`    | `32`                 | split files larger than this (MiB) into parallel chunks; `0` disables |
| `-count-only`  | `false`              | retain only per-group counts, not member spellings (bounds memory to O(groups)) |
| `-mem-limit-mb`| `0`                  | soft runtime memory limit (MiB) via `GOMEMLIMIT`/`SetMemoryLimit`; `0` disables |

Example:

```bash
./bin/anagram -workers 8 -top 10 -out result.tsv ./corpus
```

## Parallel reading (chunking)

Files are read by a bounded worker pool (default: one worker per CPU). To keep
all cores busy even on a **single huge file**, a file larger than `-chunk-mb` is
split into byte-range chunks that are read in parallel; without this, one giant
file would be pinned to a single core.

Correctness is preserved because split points are snapped forward to a word
separator (`nextBoundary`), so no word ever straddles a chunk boundary — each
word belongs to exactly one chunk. A word longer than a chunk simply yields one
larger chunk, so there is still no maximum token size. `FilesDone` counts files,
not chunks: a file is "done" only once all its chunks finish cleanly. Output is
byte-identical whether chunking is on or off.

Measured on a 1 GB single file (14 cores): **~17 s → ~2.8 s (≈6×)**, identical
results. Chunking needs a seekable file (`*os.File`); it is skipped for
non-seekable inputs, which then read whole.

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

Reading is streaming (per-file memory is O(current token length)), but by default
exact aggregation retains every distinct word, so total memory is **O(number of
distinct words)** — the inherent cost of exact in-memory counting. Peak memory at
report time is roughly the aggregation footprint plus a full materialized
`[]Result` (member slices) produced by ranking (~2x the live aggregate).

### Bounding memory

Two independent controls, addressing two different costs:

- **`-count-only` (algorithmic — the real lever).** Drops member spellings and
  keeps only per-group occurrence counts, so memory becomes **O(number of anagram
  groups)** instead of O(distinct words). On a 512 MB high-cardinality input this
  took peak heap from ~5.5 GiB to ~79 MiB (~70×) with **identical occurrence
  counts** — only the member lists (and the `-min-members > 1` filter, which needs
  them) are given up.
- **`-mem-limit-mb` (soft runtime limit).** Wraps `debug.SetMemoryLimit`
  (`GOMEMLIMIT`): the GC works harder as the heap approaches the target. This
  bounds *transient/overhead* memory and makes the process a good container
  citizen, but it **cannot shrink the live working set** — if the distinct-word
  set genuinely exceeds the limit, the GC thrashes (a "death spiral") rather than
  freeing referenced data. Pair it with a hard cgroup limit as a backstop, and use
  `-count-only` (or a future spill-to-disk mode) to actually fit high-cardinality
  inputs in bounded RAM.

Spill-to-disk / external aggregation for exact results with unbounded cardinality
is a possible future extension.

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
make fuzz     # native Go fuzzing (make fuzz FUZZTIME=1m to run longer)
make lint     # golangci-lint run (falls back to go vet + gofmt if not installed)
make fmt      # golangci-lint fmt (or gofmt -w)
```

Fuzz targets (`FuzzCanonical`, `FuzzTokenizer`) assert invariants on arbitrary
input incl. invalid UTF-8: the canonical key is sorted, idempotent, and
permutation-invariant; the tokenizer never panics, emits only word-rune tokens,
is independent of how the reader chunks bytes, and is a fixed point. Their seed
corpus also runs as part of `make test`.

Linting uses [golangci-lint](https://golangci-lint.run) v2 (config in
[`.golangci.yml`](.golangci.yml)): the standard set (errcheck, govet, ineffassign,
staticcheck, unused) plus revive, gocritic, misspell, unconvert, unparam,
errorlint, bodyclose, nilerr, and gofmt/goimports formatting. Install with
`brew install golangci-lint` (or see the site). The Docker `test` stage
(`docker build --target test .`) runs the linter and the suite in Linux.

**CI:** GitHub Actions (`.github/workflows/ci.yml`) runs `golangci-lint`, the
`-race` test suite, and a static Linux cross-build on every push and PR to `main`.

## Resilience

- **Graceful shutdown:** the first `Ctrl-C` cancels the run's context, the pipeline
  drains to a partial report, and the process exits `130`; a second `Ctrl-C` aborts
  immediately. Words already scanned are kept in the partial result.
- **Panic recovery:** a panic while processing one chunk (a bug or a pathological
  input) is recovered, recorded as that file's error, and the run continues — a
  single bad chunk cannot crash the whole job.
- **Isolated failures:** unreadable/permission-denied files are counted (once per
  file) and sampled into the summary, never aborting the run.

## Beyond the minimum

Graceful SIGINT cancellation, panic recovery, bounded error sampling, benchmarks,
`golangci-lint` + CI, and race-tested concurrency exceed the assignment's minimum
and demonstrate production practices.

## Further reading

- [`../docs/ARCHITECTURE.md`](../docs/ARCHITECTURE.md) — design, concurrency model,
  algorithms, memory model, and trade-offs.
- [`../docs/DEVELOPMENT.md`](../docs/DEVELOPMENT.md) — how the project was built,
  step by step, and how it is tested.
