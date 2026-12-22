package ingest

import (
	"bufio"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	reGoRun       = regexp.MustCompile(`^=== RUN\s+(\S+)`)
	reGoResult    = regexp.MustCompile(`^\s*--- (PASS|FAIL|SKIP):\s+(\S+)\s+\(([^)]+)\)`)
	reGoPkgLine   = regexp.MustCompile(`^(ok|FAIL)\s+(\S+)\s+([0-9.]+s|\[.*\])`)
	rePytestFail  = regexp.MustCompile(`^FAILED\s+(\S+?)(?:\s+-\s+(.*))?$`)
	rePytestPass  = regexp.MustCompile(`^PASSED\s+(\S+)`)
	reGenericFail = regexp.MustCompile(`^(?:FAIL|FAILED|ERROR|✗|✕|\[FAIL\]):?\s+([A-Za-z0-9_./:-]+)(?:\s+\(([^)]+)\))?(?:\s*[-:]\s*(.*))?$`)
	reGenericPass = regexp.MustCompile(`^(?:PASS|PASSED|✓|\[PASS\]):?\s+([A-Za-z0-9_./:-]+)(?:\s+\(([^)]+)\))?`)
	reCrashLine   = regexp.MustCompile(`(?i)(?:^panic:\s+.*|signal:\s+killed|exit (?:code|status)\s+137|out of memory|oom-killer|fatal error:.*)`)
	reStackHint   = regexp.MustCompile(`(?i)(^\s+|\tat\s+|File "|Traceback|goroutine\s+\d+|WARNING:\s+DATA RACE|Caused by:|Error:|AssertionError|panic:|signal:|exit (?:code|status)|^\w+\.go:\d+:)`)
)

// ParseCILog parses plain-text CI logs (Go test output, pytest, Jest, or generic test runners).
func ParseCILog(r io.Reader, runID, sourceFile string) (Run, error) {
	scanner := bufio.NewScanner(r)
	buf := make([]byte, 0, 64*1024)
	scanner.Buffer(buf, 4*1024*1024)

	var lines []string
	for scanner.Scan() {
		lines = append(lines, scanner.Text())
	}
	if err := scanner.Err(); err != nil {
		return Run{}, fmt.Errorf("read ci log %s: %w", sourceFile, err)
	}

	run := Run{
		ID:         runID,
		SourceFile: sourceFile,
		Format:     "log",
	}

	if isGoTestLog(lines) {
		parseGoTestLines(lines, &run)
	} else {
		parseGenericLogLines(lines, &run)
	}

	return run, nil
}

func isGoTestLog(lines []string) bool {
	for _, line := range lines {
		if reGoRun.MatchString(line) || reGoResult.MatchString(line) {
			return true
		}
	}
	return false
}

func parseGoTestLines(lines []string, run *Run) {
	currentTest := ""
	buffers := make(map[string][]string)
	var testOrder []string
	seen := make(map[string]bool)
	finished := make(map[string]bool)
	var pkgDuration time.Duration
	var caseDuration time.Duration
	var globalCrashLines []string
	prevTest := ""
	orderIdx := 0

	for _, line := range lines {
		if m := reGoRun.FindStringSubmatch(line); m != nil {
			currentTest = m[1]
			if !seen[currentTest] {
				seen[currentTest] = true
				testOrder = append(testOrder, currentTest)
			}
			continue
		}

		if m := reGoResult.FindStringSubmatch(line); m != nil {
			outcome, name, durRaw := m[1], m[2], m[3]
			dur := parseGoDuration(durRaw)
			caseDuration += dur

			status := StatusPass
			switch outcome {
			case "FAIL":
				status = StatusFail
				run.Failed++
			case "SKIP":
				status = StatusSkip
				run.Skipped++
			default:
				run.Passed++
			}

			tc := TestCase{
				RunID:      run.ID,
				SourceFile: run.SourceFile,
				Suite:      "go-test",
				Name:       name,
				FullName:   name,
				Status:     status,
				Duration:   dur,
				OrderIndex: orderIdx,
				PrevTest:   prevTest,
			}

			if status.IsFailure() {
				captured := buffers[name]
				tc.Message, tc.StackTrace = extractFailureFromLines(captured)
				if tc.Message == "" {
					tc.Message = fmt.Sprintf("test %s failed", name)
				}
			}

			run.TestCases = append(run.TestCases, tc)
			run.TotalTests++
			finished[name] = true
			orderIdx++
			if status != StatusSkip {
				prevTest = name
			}
			if currentTest == name {
				currentTest = ""
			}
			continue
		}

		if m := reGoPkgLine.FindStringSubmatch(line); m != nil {
			if d := parseGoDuration(m[3]); d > 0 {
				pkgDuration += d
			}
			if m[1] == "FAIL" && len(globalCrashLines) > 0 {
				// handled below if active test crashed
			}
			continue
		}

		if reCrashLine.MatchString(line) {
			globalCrashLines = append(globalCrashLines, line)
		}

		if currentTest != "" {
			buffers[currentTest] = append(buffers[currentTest], line)
		} else if len(globalCrashLines) > 0 {
			globalCrashLines = append(globalCrashLines, line)
		}
	}

	// Capture tests that started with === RUN but crashed/OOM'd before printing --- FAIL:
	for _, name := range testOrder {
		if finished[name] {
			continue
		}
		captured := buffers[name]
		if len(captured) == 0 && len(globalCrashLines) == 0 {
			continue
		}
		combined := append([]string{}, captured...)
		if len(combined) == 0 {
			combined = globalCrashLines
		}
		msg, stack := extractFailureFromLines(combined)
		if msg == "" {
			msg = fmt.Sprintf("test %s terminated abnormally", name)
		}
		tc := TestCase{
			RunID:       run.ID,
			SourceFile:  run.SourceFile,
			Suite:       "go-test",
			Name:        name,
			FullName:    name,
			Status:      StatusError,
			FailureType: "crash",
			Message:     msg,
			StackTrace:  stack,
			OrderIndex:  orderIdx,
			PrevTest:    prevTest,
		}
		run.TestCases = append(run.TestCases, tc)
		run.TotalTests++
		run.Errors++
		orderIdx++
		prevTest = name
	}

	if pkgDuration > 0 {
		run.Duration = pkgDuration
	} else {
		run.Duration = caseDuration
	}
}

func parseGenericLogLines(lines []string, run *Run) {
	prevTest := ""
	orderIdx := 0
	var totalDur time.Duration
	var activeFail *TestCase
	var stackLines []string

	flushActive := func() {
		if activeFail == nil {
			return
		}
		if len(stackLines) > 0 {
			activeFail.StackTrace = strings.TrimSpace(strings.Join(stackLines, "\n"))
			if activeFail.Message == "" {
				activeFail.Message, _ = extractFailureFromLines(stackLines)
			}
		}
		if activeFail.Message == "" {
			activeFail.Message = fmt.Sprintf("test %s failed", activeFail.Name)
		}
		run.TestCases = append(run.TestCases, *activeFail)
		run.TotalTests++
		if activeFail.Status == StatusError {
			run.Errors++
		} else {
			run.Failed++
		}
		prevTest = activeFail.FullName
		orderIdx++
		activeFail = nil
		stackLines = nil
	}

	var orphanCrash []string

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)

		if m := rePytestFail.FindStringSubmatch(trimmed); m != nil {
			flushActive()
			name := m[1]
			msg := strings.TrimSpace(m[2])
			activeFail = &TestCase{
				RunID:      run.ID,
				SourceFile: run.SourceFile,
				Suite:      "ci-log",
				Name:       name,
				FullName:   name,
				Status:     StatusFail,
				Message:    msg,
				OrderIndex: orderIdx,
				PrevTest:   prevTest,
			}
			continue
		}

		if m := rePytestPass.FindStringSubmatch(trimmed); m != nil {
			flushActive()
			name := m[1]
			run.TestCases = append(run.TestCases, TestCase{
				RunID:      run.ID,
				SourceFile: run.SourceFile,
				Suite:      "ci-log",
				Name:       name,
				FullName:   name,
				Status:     StatusPass,
				OrderIndex: orderIdx,
				PrevTest:   prevTest,
			})
			run.TotalTests++
			run.Passed++
			prevTest = name
			orderIdx++
			continue
		}

		if m := reGenericFail.FindStringSubmatch(trimmed); m != nil {
			flushActive()
			name := m[1]
			dur := parseGoDuration(m[2])
			totalDur += dur
			msg := strings.TrimSpace(m[3])
			activeFail = &TestCase{
				RunID:      run.ID,
				SourceFile: run.SourceFile,
				Suite:      "ci-log",
				Name:       name,
				FullName:   name,
				Status:     StatusFail,
				Duration:   dur,
				Message:    msg,
				OrderIndex: orderIdx,
				PrevTest:   prevTest,
			}
			continue
		}

		if m := reGenericPass.FindStringSubmatch(trimmed); m != nil {
			flushActive()
			name := m[1]
			dur := parseGoDuration(m[2])
			totalDur += dur
			run.TestCases = append(run.TestCases, TestCase{
				RunID:      run.ID,
				SourceFile: run.SourceFile,
				Suite:      "ci-log",
				Name:       name,
				FullName:   name,
				Status:     StatusPass,
				Duration:   dur,
				OrderIndex: orderIdx,
				PrevTest:   prevTest,
			})
			run.TotalTests++
			run.Passed++
			prevTest = name
			orderIdx++
			continue
		}

		if activeFail != nil {
			if trimmed == "" {
				if len(stackLines) > 0 {
					flushActive()
				}
				continue
			}
			if reStackHint.MatchString(line) || reCrashLine.MatchString(line) {
				stackLines = append(stackLines, line)
				continue
			}
			flushActive()
		}

		if reCrashLine.MatchString(line) {
			orphanCrash = append(orphanCrash, line)
		} else if len(orphanCrash) > 0 && (reStackHint.MatchString(line) || trimmed != "") && len(orphanCrash) < 40 {
			orphanCrash = append(orphanCrash, line)
		}
	}

	flushActive()

	if run.TotalTests == 0 && len(orphanCrash) > 0 {
		msg, stack := extractFailureFromLines(orphanCrash)
		run.TestCases = append(run.TestCases, TestCase{
			RunID:       run.ID,
			SourceFile:  run.SourceFile,
			Suite:       "ci-log",
			Name:        "suite_crash",
			FullName:    "suite_crash",
			Status:      StatusError,
			FailureType: "crash",
			Message:     msg,
			StackTrace:  stack,
			OrderIndex:  0,
		})
		run.TotalTests = 1
		run.Errors = 1
	}

	run.Duration = totalDur
}

func extractFailureFromLines(lines []string) (message, stack string) {
	var cleaned []string
	for _, l := range lines {
		if strings.TrimSpace(l) == "" {
			continue
		}
		cleaned = append(cleaned, l)
	}
	if len(cleaned) == 0 {
		return "", ""
	}
	stack = strings.Join(cleaned, "\n")

	// Prefer the most informative error/panic/race line as the message.
	for _, l := range cleaned {
		t := strings.TrimSpace(l)
		lower := strings.ToLower(t)
		if strings.Contains(lower, "warning: data race") ||
			strings.HasPrefix(lower, "panic:") ||
			strings.Contains(lower, "error:") ||
			strings.Contains(lower, "timeout") ||
			strings.Contains(lower, "deadline exceeded") ||
			strings.Contains(lower, "killed") ||
			strings.Contains(lower, "exit status 137") ||
			strings.Contains(lower, "exit code 137") ||
			strings.Contains(lower, "out of memory") ||
			strings.Contains(lower, "connection refused") ||
			strings.Contains(lower, "tls handshake") ||
			strings.Contains(lower, "duplicate key") ||
			strings.Contains(lower, "database is locked") ||
			strings.Contains(lower, "address already in use") {
			return t, stack
		}
	}

	return strings.TrimSpace(cleaned[0]), stack
}

func parseGoDuration(raw string) time.Duration {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	if d, err := time.ParseDuration(raw); err == nil {
		return d
	}
	if secs, err := strconv.ParseFloat(strings.TrimSuffix(raw, "s"), 64); err == nil && secs >= 0 {
		return time.Duration(secs * float64(time.Second))
	}
	return 0
}
