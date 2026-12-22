package cluster

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/chandanasrividya99/flakesieve/internal/ingest"
)

var (
	reTestNameNoise = regexp.MustCompile(`^(?:=== RUN|--- FAIL:|--- PASS:|FAIL\s+).*`)
	reTestLineFile  = regexp.MustCompile(`^[A-Za-z0-9_./-]+_test\.go:\d+:\s*`)
)

// Cluster represents a group of raw test failures sharing the same normalized root-cause signature.
type Cluster struct {
	ID                 string            `json:"id"`
	Signature          string            `json:"signature"`
	Count              int               `json:"count"`
	AffectedTests      []string          `json:"affected_tests"`
	AffectedRuns       []string          `json:"affected_runs"`
	SampleMessage      string            `json:"sample_message"`
	SampleStackTrace   string            `json:"sample_stack_trace"`
	FlakyTestCount     int               `json:"flaky_test_count"`
	AlwaysFailingCount int               `json:"always_failing_count"`
	Occurrences        []ingest.TestCase `json:"-"`
}

// Result holds the clustered output for an ingested dataset.
type Result struct {
	TotalFailures int       `json:"total_failures"`
	Clusters      []Cluster `json:"clusters"`
	Summary       string    `json:"summary"`
}

// BuildSignature builds a canonical normalized signature string for a failing test case.
func BuildSignature(tc ingest.TestCase) string {
	var parts []string

	if ft := Normalize(tc.FailureType); ft != "" {
		parts = append(parts, "type:"+strings.ToLower(ft))
	}

	normMsg := stripTestPrefix(Normalize(tc.Message))
	if normMsg != "" {
		parts = append(parts, "msg:"+normMsg)
	}

	normStack := Normalize(tc.StackTrace)
	if normStack != "" {
		lines := strings.Split(normStack, "\n")
		seen := make(map[string]bool)
		if normMsg != "" {
			seen[normMsg] = true
		}
		var frames []string
		for _, line := range lines {
			if reTestNameNoise.MatchString(line) {
				continue
			}
			cleaned := stripTestPrefix(line)
			if cleaned == "" || seen[cleaned] {
				continue
			}
			// Skip individual test function frames so multiple tests hitting the same root cause cluster together.
			if isTestFuncFrame(cleaned) {
				continue
			}
			seen[cleaned] = true
			frames = append(frames, cleaned)
			if len(frames) >= 3 {
				break
			}
		}
		if len(frames) > 0 {
			parts = append(parts, "trace:"+strings.Join(frames, " | "))
		}
	}

	if len(parts) == 0 {
		return "unknown:" + Normalize(tc.FullName)
	}
	return strings.Join(parts, "\n")
}

// HashSignature returns a deterministic 12-character hex SHA-256 hash of a normalized signature.
func HashSignature(signature string) string {
	sum := sha256.Sum256([]byte(signature))
	return hex.EncodeToString(sum[:])[:12]
}

// Group clusters all failing test cases in a dataset into root-cause clusters.
func Group(ds *ingest.Dataset) Result {
	if ds == nil {
		return Result{Summary: FormatSummary(0, 0)}
	}

	type acc struct {
		cluster Cluster
		tests   map[string]bool
		runs    map[string]bool
	}

	groups := make(map[string]*acc)
	totalFailures := 0

	for _, run := range ds.Runs {
		for _, tc := range run.TestCases {
			if !tc.Status.IsFailure() {
				continue
			}
			totalFailures++

			sig := BuildSignature(tc)
			id := HashSignature(sig)

			g, ok := groups[id]
			if !ok {
				g = &acc{
					cluster: Cluster{
						ID:               id,
						Signature:        sig,
						SampleMessage:    tc.Message,
						SampleStackTrace: tc.StackTrace,
					},
					tests: make(map[string]bool),
					runs:  make(map[string]bool),
				}
				groups[id] = g
			}
			g.cluster.Count++
			g.cluster.Occurrences = append(g.cluster.Occurrences, tc)
			g.tests[tc.FullName] = true
			g.runs[run.ID] = true
			if g.cluster.SampleStackTrace == "" && tc.StackTrace != "" {
				g.cluster.SampleStackTrace = tc.StackTrace
			}
		}
	}

	clusters := make([]Cluster, 0, len(groups))
	for _, g := range groups {
		for t := range g.tests {
			g.cluster.AffectedTests = append(g.cluster.AffectedTests, t)
			if h, ok := ds.Histories[t]; ok {
				if h.IsFlaky {
					g.cluster.FlakyTestCount++
				} else if h.Failures > 0 && h.Passes == 0 {
					g.cluster.AlwaysFailingCount++
				}
			}
		}
		sort.Strings(g.cluster.AffectedTests)

		for r := range g.runs {
			g.cluster.AffectedRuns = append(g.cluster.AffectedRuns, r)
		}
		sort.Strings(g.cluster.AffectedRuns)

		clusters = append(clusters, g.cluster)
	}

	sort.Slice(clusters, func(i, j int) bool {
		if clusters[i].Count != clusters[j].Count {
			return clusters[i].Count > clusters[j].Count
		}
		return clusters[i].ID < clusters[j].ID
	})

	return Result{
		TotalFailures: totalFailures,
		Clusters:      clusters,
		Summary:       FormatSummary(totalFailures, len(clusters)),
	}
}

// FormatSummary formats the human-readable collapse ratio (e.g., "140 failures → 4 root causes").
func FormatSummary(failures, rootCauses int) string {
	fLabel := "failures"
	if failures == 1 {
		fLabel = "failure"
	}
	rLabel := "root causes"
	if rootCauses == 1 {
		rLabel = "root cause"
	}
	return fmt.Sprintf("%d %s → %d %s", failures, fLabel, rootCauses, rLabel)
}

func stripTestPrefix(line string) string {
	return strings.TrimSpace(reTestLineFile.ReplaceAllString(line, ""))
}

func isTestFuncFrame(line string) bool {
	if strings.Contains(line, "_test.go:") {
		return true
	}
	if strings.Contains(line, ".Test") && strings.Contains(line, "(") {
		return true
	}
	return false
}
