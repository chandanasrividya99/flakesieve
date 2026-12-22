# AGENTS.md — FlakeSieve Development Guidelines

## Overview

FlakeSieve (`flakesieve`) is a zero-external-dependency Go CLI tool that ingests JUnit XML and plain CI logs, clusters flaky test failures into root causes, confirms flakiness via perturbation, attributes CI cost, and correlates flaky failure clusters with DriftSieve configuration diffs.

## Architecture & Package Layout

```
cmd/flakesieve/       # CLI entrypoint, flag parsing, subcommand dispatch
internal/
  ingest/             # JUnit XML & CI log parsers, multi-run loader, pass/fail flip tracking
  cluster/            # Volatile token normalization, SHA-256 signature hashing, failure grouping
  classify/           # Root-cause classification with confidence & exact matched evidence
  confirm/            # Automated perturbation runner (baseline, shuffle, isolate, throttle)
  cost/               # Wasted CI duration & blocked-merge attribution
  blame/              # DriftSieve JSON diff correlation engine
  report/             # Table, Markdown, and JSON report renderers
testdata/             # Realistic multi-run JUnit XMLs, CI logs, and DriftSieve JSON report
```

## Go Conventions

1. **Zero external dependencies**: Use the Go standard library only. Do not add third-party modules without explicit approval.
2. **Error handling**: Wrap errors with context using `fmt.Errorf("...: %w", err)`. Never silently ignore returned errors.
3. **Deterministic outputs**: Always sort map keys, slices of affected tests, clusters (by count descending, then ID ascending), and evidence tokens so output is reproducible across runs.
4. **Grounded evidence only**: Classifiers and blame correlators must emit exact matched substrings/tokens or factual counts derived directly from input data—never fabricate explanations.
5. **Interfaces for side effects**: External command execution (e.g., `internal/confirm`) must accept an injectable `Runner` interface so unit tests run fast and deterministically without spawning flaky subprocesses.
6. **Idiomatic naming & comments**: Exported types, functions, and constants should have clear GoDoc comments. Keep internal helpers focused and small.

## Testing Standards

- Write **table-driven unit tests** (`tests := []struct{ ... }`) with `t.Run(tc.name, func(t *testing.T) { ... })` across all packages.
- Cover happy paths, edge cases (empty inputs, malformed XML, unknown categories, zero-duration runs), and end-to-end integration against `testdata/`.
- Always run both race-enabled tests and static analysis before considering a change complete:

```sh
go test -v -race ./...
go vet ./...
```

## Build & Verify Commands

```sh
# Build binary
go build -o flakesieve ./cmd/flakesieve

# Run full test suite with race detector
go test -v -race ./...

# Static analysis
go vet ./...

# Smoke test against bundled testdata
./flakesieve analyze testdata/runs --drift-report testdata/driftsieve.json --format md
./flakesieve blame testdata/runs --drift-report testdata/driftsieve.json --format table
```
