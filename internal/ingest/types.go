package ingest

import "time"

// Status represents the outcome of an individual test case execution.
type Status string

const (
	StatusPass  Status = "pass"
	StatusFail  Status = "fail"
	StatusError Status = "error"
	StatusSkip  Status = "skip"
)

// IsFailure reports whether the status represents a test failure or error.
func (s Status) IsFailure() bool {
	return s == StatusFail || s == StatusError
}

// TestCase represents a single test execution from a JUnit XML report or CI log.
type TestCase struct {
	RunID       string        `json:"run_id"`
	SourceFile  string        `json:"source_file"`
	Suite       string        `json:"suite,omitempty"`
	ClassName   string        `json:"classname,omitempty"`
	Name        string        `json:"name"`
	FullName    string        `json:"full_name"`
	Status      Status        `json:"status"`
	Duration    time.Duration `json:"duration_ns"`
	FailureType string        `json:"failure_type,omitempty"`
	Message     string        `json:"message,omitempty"`
	StackTrace  string        `json:"stack_trace,omitempty"`
	OrderIndex  int           `json:"order_index"`
	PrevTest    string        `json:"prev_test,omitempty"`
}

// Run represents a single CI test run ingested from one artifact file.
type Run struct {
	ID         string        `json:"id"`
	SourceFile string        `json:"source_file"`
	Format     string        `json:"format"`
	Duration   time.Duration `json:"duration_ns"`
	TestCases  []TestCase    `json:"test_cases"`
	TotalTests int           `json:"total_tests"`
	Passed     int           `json:"passed"`
	Failed     int           `json:"failed"`
	Errors     int           `json:"errors"`
	Skipped    int           `json:"skipped"`
}

// HasFailures reports whether this run had at least one failed or errored test.
func (r Run) HasFailures() bool {
	return r.Failed > 0 || r.Errors > 0
}

// RunStatus captures a test's outcome in a specific run.
type RunStatus struct {
	RunID    string        `json:"run_id"`
	Status   Status        `json:"status"`
	PrevTest string        `json:"prev_test,omitempty"`
	Duration time.Duration `json:"duration_ns"`
}

// TestHistory aggregates outcomes for a single test across historical runs.
type TestHistory struct {
	FullName    string      `json:"full_name"`
	TotalRuns   int         `json:"total_runs"`
	Passes      int         `json:"passes"`
	Failures    int         `json:"failures"`
	Skips       int         `json:"skips"`
	Flips       int         `json:"flips"`
	FailureRate float64     `json:"failure_rate"`
	IsFlaky     bool        `json:"is_flaky"`
	RunStatuses []RunStatus `json:"run_statuses"`
}

// Dataset holds all ingested runs and computed cross-run test histories.
type Dataset struct {
	Runs           []Run                   `json:"runs"`
	Histories      map[string]*TestHistory `json:"histories"`
	TotalTestCases int                     `json:"total_test_cases"`
	TotalFailures  int                     `json:"total_failures"`
	FlakyTests     int                     `json:"flaky_tests"`
}

// MakeFullName creates a canonical test name from optional classname and name.
func MakeFullName(className, name string) string {
	if className == "" {
		return name
	}
	if name == "" {
		return className
	}
	return className + "." + name
}
