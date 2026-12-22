package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/chandanasrividya99/flakesieve/internal/blame"
	"github.com/chandanasrividya99/flakesieve/internal/classify"
	"github.com/chandanasrividya99/flakesieve/internal/cluster"
	"github.com/chandanasrividya99/flakesieve/internal/confirm"
	"github.com/chandanasrividya99/flakesieve/internal/cost"
	"github.com/chandanasrividya99/flakesieve/internal/ingest"
	"github.com/chandanasrividya99/flakesieve/internal/report"
)

// version is overridden at release build time via -ldflags "-X main.version=...".
var version = "0.1.0"

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printRootUsage(stderr)
		return 2
	}

	switch args[0] {
	case "analyze":
		return runAnalyze(args[1:], stdout, stderr)
	case "confirm":
		return runConfirm(args[1:], stdout, stderr)
	case "blame":
		return runBlame(args[1:], stdout, stderr)
	case "version", "--version", "-v":
		fmt.Fprintf(stdout, "flakesieve v%s\n", version)
		return 0
	case "help", "--help", "-h":
		printRootUsage(stdout)
		return 0
	default:
		fmt.Fprintf(stderr, "unknown subcommand %q\n\n", args[0])
		printRootUsage(stderr)
		return 2
	}
}

func runAnalyze(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("analyze", flag.ContinueOnError)
	fs.SetOutput(stderr)

	formatRaw := fs.String("format", "table", "Output format: table, md, or json")
	driftPath := fs.String("drift-report", "", "Optional path to DriftSieve JSON diff report")
	minRisk := fs.String("min-risk", "low", "Minimum DriftSieve risk level to correlate: low, medium, high, critical")
	outputPath := fs.String("output", "", "Optional output file path (defaults to stdout)")

	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: flakesieve analyze <dir-or-files...> [--format table|md|json] [--drift-report <file>] [--min-risk low|medium|high|critical] [--output <file>]")
		fs.PrintDefaults()
	}

	reordered := reorderFlags(args, map[string]bool{
		"-format": true, "--format": true,
		"-drift-report": true, "--drift-report": true,
		"-min-risk": true, "--min-risk": true,
		"-output": true, "--output": true,
	})
	if err := fs.Parse(reordered); err != nil {
		return 2
	}

	paths := fs.Args()
	if len(paths) == 0 {
		fmt.Fprintln(stderr, "error: analyze requires at least one file or directory path")
		fs.Usage()
		return 2
	}

	format, err := report.ParseFormat(*formatRaw)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 2
	}

	ds, err := ingest.Load(paths...)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}

	clusterRes := cluster.Group(ds)
	classifications := classify.ClassifyAll(clusterRes, ds)
	costSummary := cost.Calculate(ds, clusterRes)

	var blameRep *blame.Report
	if strings.TrimSpace(*driftPath) != "" {
		drift, err := blame.LoadDriftReport(*driftPath)
		if err != nil {
			fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		cor := blame.Correlate(clusterRes.Clusters, classifications, drift, blame.Options{
			MinRisk: *minRisk,
		})
		blameRep = &cor
	}

	rep := report.BuildAnalysisReport(version, ds, clusterRes, classifications, costSummary, blameRep)

	outWriter, closeFn, err := openOutput(*outputPath, stdout)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	defer closeFn()

	if err := report.RenderAnalysis(outWriter, rep, format); err != nil {
		fmt.Fprintf(stderr, "error: render report: %v\n", err)
		return 1
	}
	return 0
}

func runConfirm(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("confirm", flag.ContinueOnError)
	fs.SetOutput(stderr)

	cmdStr := fs.String("cmd", "", "Test command to execute repeatedly (required)")
	runs := fs.Int("runs", 5, "Number of executions per perturbation mode")
	modesRaw := fs.String("modes", "baseline", "Comma-separated perturbation modes: baseline,shuffle,isolate,throttle")
	testName := fs.String("test", "", "Single test name for isolate mode")
	shuffleFlag := fs.String("shuffle-flag", "", "Custom shuffle flag (defaults to -shuffle=on for go test)")
	isolateFlag := fs.String("isolate-flag", "", "Custom isolate flag (defaults to -run ^<test>$ for go test)")
	workDir := fs.String("workdir", "", "Working directory for command execution")
	timeout := fs.Duration("timeout", 2*time.Minute, "Per-run timeout duration")
	maxProcs := fs.Int("max-procs", 1, "GOMAXPROCS value for throttle mode")
	formatRaw := fs.String("format", "table", "Output format: table, md, or json")

	fs.Usage = func() {
		fmt.Fprintln(stderr, `Usage: flakesieve confirm --cmd "<test command>" [--runs 5] [--modes baseline,shuffle,isolate,throttle] [--test <name>] [--format table|md|json]`)
		fs.PrintDefaults()
	}

	if err := fs.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*cmdStr) == "" {
		fmt.Fprintln(stderr, "error: --cmd is required")
		fs.Usage()
		return 2
	}

	modes, err := confirm.ParseModes(*modesRaw)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 2
	}
	format, err := report.ParseFormat(*formatRaw)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 2
	}

	rep, err := confirm.Execute(context.Background(), confirm.Config{
		Command:     *cmdStr,
		Runs:        *runs,
		Modes:       modes,
		TestName:    *testName,
		ShuffleFlag: *shuffleFlag,
		IsolateFlag: *isolateFlag,
		WorkDir:     *workDir,
		Timeout:     *timeout,
		MaxProcs:    *maxProcs,
	})
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}

	if err := report.RenderConfirm(stdout, rep, format); err != nil {
		fmt.Fprintf(stderr, "error: render report: %v\n", err)
		return 1
	}
	return 0
}

func runBlame(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("blame", flag.ContinueOnError)
	fs.SetOutput(stderr)

	driftPath := fs.String("drift-report", "", "Path to DriftSieve JSON diff report (required)")
	minRisk := fs.String("min-risk", "low", "Minimum DriftSieve risk level: low, medium, high, critical")
	formatRaw := fs.String("format", "table", "Output format: table, md, or json")

	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: flakesieve blame <dir-or-files...> --drift-report <file> [--min-risk low|medium|high|critical] [--format table|md|json]")
		fs.PrintDefaults()
	}

	reordered := reorderFlags(args, map[string]bool{
		"-drift-report": true, "--drift-report": true,
		"-min-risk": true, "--min-risk": true,
		"-format": true, "--format": true,
	})
	if err := fs.Parse(reordered); err != nil {
		return 2
	}

	paths := fs.Args()
	if len(paths) == 0 {
		fmt.Fprintln(stderr, "error: blame requires at least one test artifact file or directory")
		fs.Usage()
		return 2
	}
	if strings.TrimSpace(*driftPath) == "" {
		fmt.Fprintln(stderr, "error: --drift-report is required")
		fs.Usage()
		return 2
	}

	format, err := report.ParseFormat(*formatRaw)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 2
	}

	ds, err := ingest.Load(paths...)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	drift, err := blame.LoadDriftReport(*driftPath)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}

	clusterRes := cluster.Group(ds)
	classifications := classify.ClassifyAll(clusterRes, ds)
	blameRep := blame.Correlate(clusterRes.Clusters, classifications, drift, blame.Options{
		MinRisk: *minRisk,
	})

	if err := report.RenderBlame(stdout, blameRep, format); err != nil {
		fmt.Fprintf(stderr, "error: render report: %v\n", err)
		return 1
	}
	return 0
}

func openOutput(path string, fallback io.Writer) (io.Writer, func(), error) {
	if strings.TrimSpace(path) == "" {
		return fallback, func() {}, nil
	}
	f, err := os.Create(path)
	if err != nil {
		return nil, nil, fmt.Errorf("create output file %s: %w", path, err)
	}
	return f, func() { _ = f.Close() }, nil
}

// reorderFlags moves flags before positional args so users can write either
// `flakesieve analyze --format json dir/` or `flakesieve analyze dir/ --format json`.
func reorderFlags(args []string, valueFlags map[string]bool) []string {
	var flags []string
	var positional []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			positional = append(positional, args[i+1:]...)
			break
		}
		if strings.HasPrefix(arg, "-") && len(arg) > 1 {
			flags = append(flags, arg)
			if !strings.Contains(arg, "=") && valueFlags[arg] && i+1 < len(args) {
				i++
				flags = append(flags, args[i])
			}
		} else {
			positional = append(positional, arg)
		}
	}
	return append(flags, positional...)
}

func printRootUsage(w io.Writer) {
	fmt.Fprintf(w, `FlakeSieve (flakesieve) v%s — Flaky Test Root-Cause Clustering, Perturbation Confirmation & CI Cost Attribution

Usage:
  flakesieve <command> [flags] [args]

Commands:
  analyze   Ingest JUnit XML / CI logs, cluster root causes, classify flakes, attribute CI cost
  confirm   Repeatedly run a test command across perturbation modes to prove flakiness
  blame     Correlate flaky failure clusters against a DriftSieve JSON config diff report
  version   Print version information
  help      Show this help message

Examples:
  flakesieve analyze testdata/runs --format table
  flakesieve analyze testdata/runs --drift-report testdata/driftsieve.json --format md
  flakesieve confirm --cmd "go test ./..." --runs 5 --modes baseline,shuffle,throttle
  flakesieve blame testdata/runs --drift-report testdata/driftsieve.json --format json
`, version)
}
