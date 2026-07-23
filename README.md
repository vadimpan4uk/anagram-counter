# Anagram Counter

A Go CLI that concurrently reads every text file in a directory, groups words into
anagram sets, and reports the groups with their total occurrence counts — built to
stay correct and fast from hundreds of MB up to several GB of input.

```bash
cd app
make build
./bin/anagram <dir>
```

## Layout

- **[`app/`](app/)** — the Go module (standard library only, no third-party deps).
- **[`app/README.md`](app/README.md)** — usage, flags, output, assumptions.
- **[`docs/ARCHITECTURE.md`](docs/ARCHITECTURE.md)** — design, concurrency model,
  algorithms, and trade-offs.
- **[`docs/DEVELOPMENT.md`](docs/DEVELOPMENT.md)** — how it was built, step by step,
  and how it is tested.

## Highlights

- Bounded worker pool with lock-free, worker-local aggregation and a merge step.
- Parallel **chunked reading** of a single large file (~7× on 2 GB), with
  boundary-safe splitting that keeps output byte-identical to whole-file reading.
- Memory controls: `-count-only` (O(groups), ~70× less heap on high-cardinality
  input) and a soft `-mem-limit-mb`.
- Graceful two-stage `SIGINT`, per-chunk panic recovery, per-file error isolation.
- Deterministic output, streaming reads, no maximum token size.
- Tested with the race detector, property tests, fuzzing, benchmarks, and CI; ships
  as a static Linux container image.
