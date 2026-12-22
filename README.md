# FlakeSieve (`flakesieve`) v0.1.0

A zero-external-dependency Go CLI tool that ingests JUnit XML reports and plain CI logs, clusters flaky test failures into normalized root causes, classifies failure modes with grounded evidence, confirms flakiness via automated perturbation, attributes wasted CI time and blocked merges, and correlates flakes with DriftSieve configuration diffs.

## Features

- **Multi-format Ingestion (`internal/ingest`)**: Parses JUnit XML (`<testsuites>`, `<testsuite>`, `<testcase>`, `<failure>`, `<error>`) and plain CI logs (Go `go test -v`, pytest, Jest/generic test runners). Loads single files or directories of historical runs to track pass/fail flips and failure rates across runs.
- **Signature Normalization & Clustering (`internal/cluster`)**: Strips volatile tokens (ISO timestamps, UUIDs, hex memory addresses, ephemeral ports, PIDs, goroutine IDs, temp paths, and variable durations) and hashes canonical signatures to collapse raw failures into root-cause clusters (e.g., `46 failures → 4 root causes`).
- **Grounded Root-Cause Classification (`internal/classify`)**: Classifies each cluster into `timing_async`, `test_order`, `shared_state`, `infra_network`, `resource_limits`, or `unknown`, reporting a confidence score and the exact matched evidence tokens.
- **Automated Flake Confirmation (`internal/confirm`)**: Repeatedly runs a test command across perturbation modes (`baseline`, `shuffle`, `isolate`, `throttle`) to empirically prove flakiness and report pass/fail rates per mode.
- **CI Cost Attribution (`internal/cost`)**: Computes wasted CI minutes/hours from failed runs and estimates blocked merges (runs where flaky clusters caused an otherwise-passing suite to fail) per cluster and overall.
- **DriftSieve Correlation (`internal/blame`)**: Matches cluster categories and failure keywords against high-risk configuration diffs from `driftsieve diff --format json`.
- **Flexible Reporting (`internal/report`)**: Renders results as aligned terminal `table`, GitHub-flavored Markdown (`md`), or structured `json`.

## Installation

Requires Go 1.22+ (zero external dependencies).

```sh
git clone https://github.com/chandanasrividya99/flakesieve.git
cd flakesieve
go build -o flakesieve ./cmd/flakesieve
```

## Usage

### 1. Analyze Historical CI Runs

```sh
# Terminal table summary
flakesieve analyze testdata/runs

# Markdown report with DriftSieve correlation
flakesieve analyze testdata/runs --drift-report testdata/driftsieve.json --format md

# JSON output for automation
flakesieve analyze testdata/runs --drift-report testdata/driftsieve.json --format json
```

### 2. Confirm Flakiness via Perturbation

```sh
# Run baseline + shuffle + throttle perturbation modes (5 runs each)
flakesieve confirm --cmd "go test ./..." --runs 5 --modes baseline,shuffle,throttle

# Isolate a single test alongside shuffle
flakesieve confirm --cmd "go test ./pkg/checkout" --runs 10 --modes baseline,shuffle,isolate,throttle --test TestCheckoutRace

# Custom shuffle flag for non-Go test runners
flakesieve confirm --cmd "pytest tests/" --runs 5 --modes baseline,shuffle --shuffle-flag "--random-order"
```

Perturbation modes:
- `baseline`: Repeats the command N times as-is (automatically adds `-count=1` for `go test` to disable test caching).
- `shuffle`: Injects `-shuffle=on` for `go test` (or `--shuffle-flag` for other runners).
- `isolate`: Runs a single test via `-run ^<TestName>$` for `go test` (or `--isolate-flag`).
- `throttle`: Constrains execution concurrency via `GOMAXPROCS=1` (configurable with `--max-procs`).

### 3. Correlate Flakes with DriftSieve Config Diffs

```sh
flakesieve blame testdata/runs --drift-report testdata/driftsieve.json --format table
flakesieve blame testdata/runs --drift-report testdata/driftsieve.json --min-risk high --format md
```

## Development & Testing

```sh
go test -v -race ./...
go vet ./...
```

## License

MIT — see [LICENSE](LICENSE).
