package confirm

import (
	"context"
	"strings"
	"testing"
	"time"
)

type fakeRunner struct {
	fn func(call int, cmdLine string, env []string) (int, string, time.Duration, error)
	n  int
}

func (f *fakeRunner) Run(_ context.Context, cmdLine string, env []string, _ string) (int, string, time.Duration, error) {
	f.n++
	return f.fn(f.n, cmdLine, env)
}

func TestBuildModeCommand(t *testing.T) {
	tests := []struct {
		name        string
		cfg         Config
		mode        Mode
		wantCmdSubs []string
		wantEnvSubs []string
	}{
		{
			name:        "go test baseline injects -count=1",
			cfg:         Config{Command: "go test ./pkg/..."},
			mode:        ModeBaseline,
			wantCmdSubs: []string{"go test", "-count=1", "./pkg/..."},
		},
		{
			name:        "go test shuffle injects -shuffle=on",
			cfg:         Config{Command: "go test ./..."},
			mode:        ModeShuffle,
			wantCmdSubs: []string{"-shuffle=on", "-count=1"},
		},
		{
			name:        "go test isolate with test name injects -run",
			cfg:         Config{Command: "go test ./...", TestName: "TestCheckout"},
			mode:        ModeIsolate,
			wantCmdSubs: []string{"-run ^TestCheckout$", "-count=1"},
		},
		{
			name:        "go test throttle sets GOMAXPROCS=1 and -p 1",
			cfg:         Config{Command: "go test ./...", MaxProcs: 1},
			mode:        ModeThrottle,
			wantCmdSubs: []string{"-p 1", "-count=1"},
			wantEnvSubs: []string{"GOMAXPROCS=1"},
		},
		{
			name:        "custom shuffle flag for pytest",
			cfg:         Config{Command: "pytest tests/", ShuffleFlag: "--random-order"},
			mode:        ModeShuffle,
			wantCmdSubs: []string{"pytest tests/", "--random-order"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cmd, env, err := BuildModeCommand(tc.cfg, tc.mode)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			for _, sub := range tc.wantCmdSubs {
				if !strings.Contains(cmd, sub) {
					t.Errorf("cmd = %q, want substring %q", cmd, sub)
				}
			}
			envJoined := strings.Join(env, " ")
			for _, sub := range tc.wantEnvSubs {
				if !strings.Contains(envJoined, sub) {
					t.Errorf("env = %q, want substring %q", envJoined, sub)
				}
			}
		})
	}
}

func TestExecuteVerdicts(t *testing.T) {
	tests := []struct {
		name        string
		modes       []Mode
		runs        int
		runnerFn    func(call int, cmdLine string, env []string) (int, string, time.Duration, error)
		wantFlaky   bool
		wantVerdict string
	}{
		{
			name:  "intermittent failure within baseline confirms flaky",
			modes: []Mode{ModeBaseline},
			runs:  4,
			runnerFn: func(call int, _ string, _ []string) (int, string, time.Duration, error) {
				if call%2 == 0 {
					return 1, "FAIL", 50 * time.Millisecond, nil
				}
				return 0, "PASS", 40 * time.Millisecond, nil
			},
			wantFlaky:   true,
			wantVerdict: "CONFIRMED_FLAKY",
		},
		{
			name:  "passes in isolate but fails in shuffle confirms order dependency",
			modes: []Mode{ModeIsolate, ModeShuffle},
			runs:  3,
			runnerFn: func(_ int, cmdLine string, _ []string) (int, string, time.Duration, error) {
				if strings.Contains(cmdLine, "-shuffle=on") {
					return 1, "FAIL", 30 * time.Millisecond, nil
				}
				return 0, "PASS", 20 * time.Millisecond, nil
			},
			wantFlaky:   true,
			wantVerdict: "CONFIRMED_ORDER_DEPENDENT",
		},
		{
			name:  "passes in baseline but fails in throttle confirms timing sensitivity",
			modes: []Mode{ModeBaseline, ModeThrottle},
			runs:  3,
			runnerFn: func(_ int, _ string, env []string) (int, string, time.Duration, error) {
				if strings.Contains(strings.Join(env, ","), "GOMAXPROCS=1") {
					return 1, "TIMEOUT", 100 * time.Millisecond, nil
				}
				return 0, "PASS", 25 * time.Millisecond, nil
			},
			wantFlaky:   true,
			wantVerdict: "CONFIRMED_TIMING_SENSITIVE",
		},
		{
			name:  "all pass reports consistent pass",
			modes: []Mode{ModeBaseline, ModeShuffle},
			runs:  2,
			runnerFn: func(_ int, _ string, _ []string) (int, string, time.Duration, error) {
				return 0, "PASS", 10 * time.Millisecond, nil
			},
			wantFlaky:   false,
			wantVerdict: "CONSISTENT_PASS",
		},
		{
			name:  "all fail reports consistent fail",
			modes: []Mode{ModeBaseline},
			runs:  2,
			runnerFn: func(_ int, _ string, _ []string) (int, string, time.Duration, error) {
				return 1, "FAIL", 10 * time.Millisecond, nil
			},
			wantFlaky:   false,
			wantVerdict: "CONSISTENT_FAIL",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rep, err := Execute(context.Background(), Config{
				Command:  "go test ./...",
				Runs:     tc.runs,
				Modes:    tc.modes,
				TestName: "TestSample",
				Runner:   &fakeRunner{fn: tc.runnerFn},
			})
			if err != nil {
				t.Fatalf("Execute error: %v", err)
			}
			if rep.ConfirmedFlaky != tc.wantFlaky {
				t.Errorf("ConfirmedFlaky = %v, want %v", rep.ConfirmedFlaky, tc.wantFlaky)
			}
			if rep.Verdict != tc.wantVerdict {
				t.Errorf("Verdict = %q, want %q", rep.Verdict, tc.wantVerdict)
			}
		})
	}
}

func TestParseModes(t *testing.T) {
	modes, err := ParseModes("baseline, shuffle, isolate, throttle, baseline")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(modes) != 4 {
		t.Fatalf("len(modes) = %d, want 4", len(modes))
	}
	if _, err := ParseModes("invalid"); err == nil {
		t.Fatalf("expected error for invalid mode")
	}
}
