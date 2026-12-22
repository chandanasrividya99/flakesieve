package confirm

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"strings"
	"time"
)

// Mode identifies a perturbation mode used to confirm flakiness.
type Mode string

const (
	ModeBaseline Mode = "baseline"
	ModeShuffle  Mode = "shuffle"
	ModeIsolate  Mode = "isolate"
	ModeThrottle Mode = "throttle"
)

// Runner executes a shell command and returns exit code, combined output, and elapsed duration.
type Runner interface {
	Run(ctx context.Context, cmdLine string, env []string, workDir string) (exitCode int, output string, dur time.Duration, err error)
}

// ExecRunner executes commands via the local shell (`sh -c`).
type ExecRunner struct{}

// Run executes cmdLine under sh -c with extra env variables and optional workDir.
func (ExecRunner) Run(ctx context.Context, cmdLine string, env []string, workDir string) (int, string, time.Duration, error) {
	start := time.Now()
	cmd := exec.CommandContext(ctx, "sh", "-c", cmdLine)
	if workDir != "" {
		cmd.Dir = workDir
	}
	if len(env) > 0 {
		cmd.Env = append(os.Environ(), env...)
	}

	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf

	err := cmd.Run()
	dur := time.Since(start)
	output := truncateOutput(buf.String(), 4096)

	if err == nil {
		return 0, output, dur, nil
	}

	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode(), output, dur, nil
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return 124, output + "\n[flakesieve] command timed out", dur, nil
	}
	return -1, output, dur, err
}

// Config configures automated flake confirmation runs.
type Config struct {
	Command     string
	Runs        int
	Modes       []Mode
	TestName    string
	ShuffleFlag string
	IsolateFlag string
	WorkDir     string
	Timeout     time.Duration
	MaxProcs    int
	ExtraEnv    []string
	Runner      Runner
}

// RunOutcome captures the result of one execution iteration.
type RunOutcome struct {
	Iteration int           `json:"iteration"`
	Passed    bool          `json:"passed"`
	ExitCode  int           `json:"exit_code"`
	Duration  time.Duration `json:"duration_ns"`
	Output    string        `json:"output,omitempty"`
}

// ModeResult aggregates pass/fail statistics for a single perturbation mode.
type ModeResult struct {
	Mode          Mode          `json:"mode"`
	Command       string        `json:"command"`
	Env           []string      `json:"env,omitempty"`
	Runs          int           `json:"runs"`
	Passed        int           `json:"passed"`
	Failed        int           `json:"failed"`
	PassRate      float64       `json:"pass_rate"`
	FailRate      float64       `json:"fail_rate"`
	Flaky         bool          `json:"flaky"`
	TotalDuration time.Duration `json:"total_duration_ns"`
	AvgDuration   time.Duration `json:"avg_duration_ns"`
	Outcomes      []RunOutcome  `json:"outcomes"`
}

// Report summarizes flake confirmation across all configured perturbation modes.
type Report struct {
	BaseCommand    string       `json:"base_command"`
	RunsPerMode    int          `json:"runs_per_mode"`
	ConfirmedFlaky bool         `json:"confirmed_flaky"`
	Verdict        string       `json:"verdict"`
	Summary        string       `json:"summary"`
	ModeResults    []ModeResult `json:"mode_results"`
}

// ParseModes parses a comma-separated list of perturbation mode names.
func ParseModes(raw string) ([]Mode, error) {
	if strings.TrimSpace(raw) == "" {
		return []Mode{ModeBaseline}, nil
	}
	parts := strings.Split(raw, ",")
	seen := make(map[Mode]bool)
	modes := make([]Mode, 0, len(parts))
	for _, p := range parts {
		m := Mode(strings.ToLower(strings.TrimSpace(p)))
		switch m {
		case ModeBaseline, ModeShuffle, ModeIsolate, ModeThrottle:
			if !seen[m] {
				seen[m] = true
				modes = append(modes, m)
			}
		default:
			return nil, fmt.Errorf("unknown perturbation mode %q (valid: baseline, shuffle, isolate, throttle)", p)
		}
	}
	return modes, nil
}

// BuildModeCommand constructs the perturbed command line and environment variables for a mode.
func BuildModeCommand(cfg Config, mode Mode) (string, []string, error) {
	base := strings.TrimSpace(cfg.Command)
	if base == "" {
		return "", nil, fmt.Errorf("command must not be empty")
	}

	isGoTest := isGoTestCommand(base)
	cmd := base
	if isGoTest && !strings.Contains(cmd, "-count=") && !strings.Contains(cmd, "-count ") {
		cmd = insertGoTestFlag(cmd, "-count=1")
	}

	env := append([]string{}, cfg.ExtraEnv...)

	switch mode {
	case ModeBaseline:
		return cmd, env, nil

	case ModeShuffle:
		flag := strings.TrimSpace(cfg.ShuffleFlag)
		if flag == "" {
			if isGoTest {
				flag = "-shuffle=on"
			} else {
				flag = "--shuffle"
			}
		}
		if isGoTest {
			cmd = insertGoTestFlag(cmd, flag)
		} else {
			cmd = cmd + " " + flag
		}
		return cmd, env, nil

	case ModeIsolate:
		flag := strings.TrimSpace(cfg.IsolateFlag)
		if flag != "" {
			if isGoTest {
				cmd = insertGoTestFlag(cmd, flag)
			} else {
				cmd = cmd + " " + flag
			}
			return cmd, env, nil
		}
		if strings.TrimSpace(cfg.TestName) != "" {
			if isGoTest {
				cmd = insertGoTestFlag(cmd, fmt.Sprintf("-run ^%s$", cfg.TestName))
			} else {
				cmd = cmd + " " + cfg.TestName
			}
			return cmd, env, nil
		}
		if isGoTest {
			cmd = insertGoTestFlag(cmd, "-parallel 1")
			return cmd, env, nil
		}
		return cmd, env, nil

	case ModeThrottle:
		maxProcs := cfg.MaxProcs
		if maxProcs <= 0 {
			maxProcs = 1
		}
		env = append(env, fmt.Sprintf("GOMAXPROCS=%d", maxProcs))
		if isGoTest && !strings.Contains(cmd, "-p ") && !strings.Contains(cmd, "-p=") {
			cmd = insertGoTestFlag(cmd, fmt.Sprintf("-p %d", maxProcs))
		}
		return cmd, env, nil

	default:
		return "", nil, fmt.Errorf("unsupported mode %q", mode)
	}
}

// Execute runs the configured perturbation modes and evaluates whether flakiness is confirmed.
func Execute(ctx context.Context, cfg Config) (Report, error) {
	if strings.TrimSpace(cfg.Command) == "" {
		return Report{}, fmt.Errorf("confirm requires a non-empty --cmd")
	}
	if cfg.Runs <= 0 {
		cfg.Runs = 5
	}
	if len(cfg.Modes) == 0 {
		cfg.Modes = []Mode{ModeBaseline}
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 2 * time.Minute
	}
	runner := cfg.Runner
	if runner == nil {
		runner = ExecRunner{}
	}

	rep := Report{
		BaseCommand: cfg.Command,
		RunsPerMode: cfg.Runs,
		ModeResults: make([]ModeResult, 0, len(cfg.Modes)),
	}

	for _, mode := range cfg.Modes {
		cmdLine, env, err := BuildModeCommand(cfg, mode)
		if err != nil {
			return Report{}, err
		}

		mr := ModeResult{
			Mode:     mode,
			Command:  cmdLine,
			Env:      env,
			Runs:     cfg.Runs,
			Outcomes: make([]RunOutcome, 0, cfg.Runs),
		}

		for i := 1; i <= cfg.Runs; i++ {
			runCtx, cancel := context.WithTimeout(ctx, cfg.Timeout)
			exitCode, output, dur, runErr := runner.Run(runCtx, cmdLine, env, cfg.WorkDir)
			cancel()
			if runErr != nil {
				return Report{}, fmt.Errorf("mode %s iteration %d failed to execute: %w", mode, i, runErr)
			}

			passed := exitCode == 0
			if passed {
				mr.Passed++
			} else {
				mr.Failed++
			}
			mr.TotalDuration += dur
			mr.Outcomes = append(mr.Outcomes, RunOutcome{
				Iteration: i,
				Passed:    passed,
				ExitCode:  exitCode,
				Duration:  dur,
				Output:    output,
			})
		}

		if mr.Runs > 0 {
			mr.PassRate = round2(float64(mr.Passed) / float64(mr.Runs))
			mr.FailRate = round2(float64(mr.Failed) / float64(mr.Runs))
			mr.AvgDuration = mr.TotalDuration / time.Duration(mr.Runs)
		}
		mr.Flaky = mr.Passed > 0 && mr.Failed > 0
		rep.ModeResults = append(rep.ModeResults, mr)
	}

	evaluateVerdict(&rep)
	return rep, nil
}

func evaluateVerdict(rep *Report) {
	anyFlaky := false
	anyPass := false
	anyFail := false
	byMode := make(map[Mode]ModeResult, len(rep.ModeResults))

	for _, mr := range rep.ModeResults {
		byMode[mr.Mode] = mr
		if mr.Flaky {
			anyFlaky = true
		}
		if mr.Passed > 0 {
			anyPass = true
		}
		if mr.Failed > 0 {
			anyFail = true
		}
	}

	switch {
	case anyFlaky:
		rep.ConfirmedFlaky = true
		rep.Verdict = "CONFIRMED_FLAKY"
		rep.Summary = "Non-deterministic pass/fail flips observed within at least one perturbation mode."
	case anyPass && anyFail:
		rep.ConfirmedFlaky = true
		iso, hasIso := byMode[ModeIsolate]
		shuf, hasShuf := byMode[ModeShuffle]
		base, hasBase := byMode[ModeBaseline]
		throt, hasThrot := byMode[ModeThrottle]

		if hasIso && iso.Failed == 0 && ((hasShuf && shuf.Failed > 0) || (hasBase && base.Failed > 0)) {
			rep.Verdict = "CONFIRMED_ORDER_DEPENDENT"
			rep.Summary = "Passed consistently in isolate mode but failed under shuffle/baseline execution."
		} else if hasBase && base.Failed == 0 && hasThrot && throt.Failed > 0 {
			rep.Verdict = "CONFIRMED_TIMING_SENSITIVE"
			rep.Summary = "Passed in baseline mode but failed under CPU-throttled (GOMAXPROCS) execution."
		} else {
			rep.Verdict = "CONFIRMED_FLAKY"
			rep.Summary = "Pass/fail behavior diverged across perturbation modes."
		}
	case anyPass && !anyFail:
		rep.ConfirmedFlaky = false
		rep.Verdict = "CONSISTENT_PASS"
		rep.Summary = "All runs passed across every perturbation mode; no flakiness observed."
	default:
		rep.ConfirmedFlaky = false
		rep.Verdict = "CONSISTENT_FAIL"
		rep.Summary = "All runs failed across every perturbation mode; likely a deterministic failure."
	}
}

func isGoTestCommand(cmd string) bool {
	fields := strings.Fields(cmd)
	for i := 0; i < len(fields)-1; i++ {
		if fields[i] == "go" && fields[i+1] == "test" {
			return true
		}
	}
	return false
}

// insertGoTestFlag inserts a flag right after "go test" so it precedes package arguments.
func insertGoTestFlag(cmd, flag string) string {
	idx := strings.Index(cmd, "go test")
	if idx < 0 {
		return cmd + " " + flag
	}
	insertAt := idx + len("go test")
	return cmd[:insertAt] + " " + flag + cmd[insertAt:]
}

func truncateOutput(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	return s[:maxBytes] + "\n... (truncated)"
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}
