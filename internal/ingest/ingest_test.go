package ingest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseJUnit(t *testing.T) {
	tests := []struct {
		name        string
		xml         string
		wantErr     bool
		wantTotal   int
		wantPassed  int
		wantFailed  int
		wantErrors  int
		wantSkipped int
		wantDur     time.Duration
		wantPrev    map[string]string
	}{
		{
			name: "testsuites wrapper with pass fail error skip",
			xml: `<?xml version="1.0" encoding="UTF-8"?>
<testsuites time="12.5">
  <testsuite name="api" time="12.5">
    <testcase classname="pkg/api" name="TestA" time="1.0"/>
    <testcase classname="pkg/api" name="TestB" time="2.0">
      <failure type="AssertError" message="boom">stack line 1</failure>
    </testcase>
    <testcase classname="pkg/api" name="TestC" time="0.5">
      <error type="Panic" message="nil ptr">goroutine 1</error>
    </testcase>
    <testcase classname="pkg/api" name="TestD" time="0.0">
      <skipped message="not supported"/>
    </testcase>
  </testsuite>
</testsuites>`,
			wantTotal:   4,
			wantPassed:  1,
			wantFailed:  1,
			wantErrors:  1,
			wantSkipped: 1,
			wantDur:     12500 * time.Millisecond,
			wantPrev: map[string]string{
				"pkg/api.TestA": "",
				"pkg/api.TestB": "pkg/api.TestA",
				"pkg/api.TestC": "pkg/api.TestB",
			},
		},
		{
			name: "bare testsuite root without time attribute falls back to testcase sum",
			xml: `<testsuite name="unit">
  <testcase classname="math" name="TestAdd" time="1.25"/>
  <testcase classname="math" name="TestSub" time="0.75"/>
</testsuite>`,
			wantTotal:  2,
			wantPassed: 2,
			wantDur:    2 * time.Second,
		},
		{
			name:    "empty xml returns error",
			xml:     "   ",
			wantErr: true,
		},
		{
			name:    "unsupported root element returns error",
			xml:     "<report><item/></report>",
			wantErr: true,
		},
		{
			name:    "malformed xml returns error",
			xml:     "<testsuite><testcase></testsuite>",
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			run, err := ParseJUnit(strings.NewReader(tc.xml), "run-test", "test.xml")
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if run.TotalTests != tc.wantTotal {
				t.Errorf("TotalTests = %d, want %d", run.TotalTests, tc.wantTotal)
			}
			if run.Passed != tc.wantPassed || run.Failed != tc.wantFailed || run.Errors != tc.wantErrors || run.Skipped != tc.wantSkipped {
				t.Errorf("counts = (P:%d F:%d E:%d S:%d), want (P:%d F:%d E:%d S:%d)",
					run.Passed, run.Failed, run.Errors, run.Skipped,
					tc.wantPassed, tc.wantFailed, tc.wantErrors, tc.wantSkipped)
			}
			if run.Duration != tc.wantDur {
				t.Errorf("Duration = %v, want %v", run.Duration, tc.wantDur)
			}
			for fullName, wantPrev := range tc.wantPrev {
				found := false
				for _, item := range run.TestCases {
					if item.FullName == fullName {
						found = true
						if item.PrevTest != wantPrev {
							t.Errorf("%s PrevTest = %q, want %q", fullName, item.PrevTest, wantPrev)
						}
					}
				}
				if !found {
					t.Errorf("test case %q not found", fullName)
				}
			}
		})
	}
}

func TestParseCILog(t *testing.T) {
	tests := []struct {
		name       string
		log        string
		wantTotal  int
		wantPassed int
		wantFailed int
		wantErrors int
		wantMsgSub string
	}{
		{
			name: "go test verbose output with pass fail skip",
			log: `=== RUN   TestAlpha
--- PASS: TestAlpha (0.01s)
=== RUN   TestBeta
    beta_test.go:42: context deadline exceeded after 5.01s
    goroutine 12 [running]:
--- FAIL: TestBeta (5.02s)
=== RUN   TestGamma
--- SKIP: TestGamma (0.00s)
FAIL	example.com/pkg	6.200s`,
			wantTotal:  3,
			wantPassed: 1,
			wantFailed: 1,
			wantMsgSub: "context deadline exceeded",
		},
		{
			name: "go test abrupt OOM crash without --- FAIL line",
			log: `=== RUN   TestHeavyLoad
signal: killed
exit status 137`,
			wantTotal:  1,
			wantErrors: 1,
			wantMsgSub: "signal: killed",
		},
		{
			name: "pytest style pass and fail lines",
			log: `PASSED tests/test_auth.py::test_login
FAILED tests/test_auth.py::test_token_refresh - TimeoutError: connection timed out
    at tests/test_auth.py:88`,
			wantTotal:  2,
			wantPassed: 1,
			wantFailed: 1,
			wantMsgSub: "TimeoutError",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			run, err := ParseCILog(strings.NewReader(tc.log), "run-log", "ci.log")
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if run.TotalTests != tc.wantTotal || run.Passed != tc.wantPassed || run.Failed != tc.wantFailed || run.Errors != tc.wantErrors {
				t.Errorf("counts = (T:%d P:%d F:%d E:%d), want (T:%d P:%d F:%d E:%d)",
					run.TotalTests, run.Passed, run.Failed, run.Errors,
					tc.wantTotal, tc.wantPassed, tc.wantFailed, tc.wantErrors)
			}
			if tc.wantMsgSub != "" {
				found := false
				for _, item := range run.TestCases {
					if item.Status.IsFailure() && strings.Contains(item.Message, tc.wantMsgSub) {
						found = true
					}
				}
				if !found {
					t.Errorf("expected failing test message containing %q, got %+v", tc.wantMsgSub, run.TestCases)
				}
			}
		})
	}
}

func TestLoadDirectoryAndFlipTracking(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"run-1.xml": `<testsuite time="10"><testcase classname="s" name="TestFlaky" time="1"><failure message="timeout"/></testcase><testcase classname="s" name="TestStable" time="1"/></testsuite>`,
		"run-2.xml": `<testsuite time="10"><testcase classname="s" name="TestFlaky" time="1"/><testcase classname="s" name="TestStable" time="1"/></testsuite>`,
		"run-10.xml": `<testsuite time="10"><testcase classname="s" name="TestFlaky" time="1"><failure message="timeout"/></testcase><testcase classname="s" name="TestStable" time="1"/></testsuite>`,
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}

	ds, err := Load(dir)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if len(ds.Runs) != 3 {
		t.Fatalf("len(Runs) = %d, want 3", len(ds.Runs))
	}
	// Verify natural ordering: run-1, run-2, run-10 (not run-1, run-10, run-2)
	if ds.Runs[0].ID != "run-1" || ds.Runs[1].ID != "run-2" || ds.Runs[2].ID != "run-10" {
		t.Errorf("unexpected run order: %s, %s, %s", ds.Runs[0].ID, ds.Runs[1].ID, ds.Runs[2].ID)
	}
	h := ds.Histories["s.TestFlaky"]
	if h == nil {
		t.Fatalf("missing history for s.TestFlaky")
	}
	if !h.IsFlaky || h.Passes != 1 || h.Failures != 2 || h.Flips != 2 {
		t.Errorf("TestFlaky history = %+v, want IsFlaky=true Passes=1 Failures=2 Flips=2", h)
	}
	if ds.FlakyTests != 1 {
		t.Errorf("FlakyTests = %d, want 1", ds.FlakyTests)
	}
}
