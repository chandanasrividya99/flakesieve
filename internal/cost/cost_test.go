package cost

import (
	"testing"
	"time"

	"github.com/chandanasrividya99/flakesieve/internal/cluster"
	"github.com/chandanasrividya99/flakesieve/internal/ingest"
)

func TestCalculateCostAndBlockedMerges(t *testing.T) {
	runs := []ingest.Run{
		{
			// Run 1: fails due ONLY to flaky test A (sole blocked merge, 3m wasted)
			ID:       "run-01",
			Duration: 3 * time.Minute,
			TotalTests: 3,
			Passed:   2,
			Failed:   1,
			TestCases: []ingest.TestCase{
				{RunID: "run-01", FullName: "TestFlakyA", Status: ingest.StatusFail, Duration: 5 * time.Second, Message: "context deadline exceeded"},
				{RunID: "run-01", FullName: "TestFlakyB", Status: ingest.StatusPass, Duration: 1 * time.Second},
				{RunID: "run-01", FullName: "TestBroken", Status: ingest.StatusPass, Duration: 1 * time.Second},
			},
		},
		{
			// Run 2: all pass (2m, 0 wasted)
			ID:         "run-02",
			Duration:   2 * time.Minute,
			TotalTests: 3,
			Passed:     3,
			TestCases: []ingest.TestCase{
				{RunID: "run-02", FullName: "TestFlakyA", Status: ingest.StatusPass, Duration: 1 * time.Second},
				{RunID: "run-02", FullName: "TestFlakyB", Status: ingest.StatusPass, Duration: 1 * time.Second},
				{RunID: "run-02", FullName: "TestBroken", Status: ingest.StatusPass, Duration: 1 * time.Second},
			},
		},
		{
			// Run 3: fails due to both flaky A and flaky B (4m wasted, split 2m each, blocked merge)
			ID:         "run-03",
			Duration:   4 * time.Minute,
			TotalTests: 3,
			Passed:     1,
			Failed:     2,
			TestCases: []ingest.TestCase{
				{RunID: "run-03", FullName: "TestFlakyA", Status: ingest.StatusFail, Duration: 5 * time.Second, Message: "context deadline exceeded"},
				{RunID: "run-03", FullName: "TestFlakyB", Status: ingest.StatusFail, Duration: 3 * time.Second, Message: "pq: deadlock detected"},
				{RunID: "run-03", FullName: "TestBroken", Status: ingest.StatusPass, Duration: 1 * time.Second},
			},
		},
		{
			// Run 4: fails due to flaky A + non-flaky TestAlwaysFail (6m wasted, NOT a blocked merge because deterministic failure occurred)
			ID:         "run-04",
			Duration:   6 * time.Minute,
			TotalTests: 3,
			Passed:     1,
			Failed:     2,
			TestCases: []ingest.TestCase{
				{RunID: "run-04", FullName: "TestFlakyA", Status: ingest.StatusFail, Duration: 5 * time.Second, Message: "context deadline exceeded"},
				{RunID: "run-04", FullName: "TestFlakyB", Status: ingest.StatusPass, Duration: 1 * time.Second},
				{RunID: "run-04", FullName: "TestAlwaysFail", Status: ingest.StatusFail, Duration: 1 * time.Second, Message: "assertion error expected 1 got 2"},
			},
		},
	}

	ds := ingest.BuildDataset(runs)
	res := cluster.Group(ds)
	summary := Calculate(ds, res)

	if summary.TotalRuns != 4 || summary.FailedRuns != 3 {
		t.Fatalf("runs = %d/%d failed, want 4/3", summary.TotalRuns, summary.FailedRuns)
	}
	// Total wasted = 3m + 4m + 6m = 13m
	if summary.TotalWastedMinutes != 13.0 {
		t.Errorf("TotalWastedMinutes = %.2f, want 13.00", summary.TotalWastedMinutes)
	}
	// Blocked merges = Run 1 and Run 3 (Run 4 had a deterministic always-failing test)
	if summary.BlockedMerges != 2 {
		t.Errorf("BlockedMerges = %d, want 2", summary.BlockedMerges)
	}

	// Verify cluster A gets 3m + 2m + 3m = 8m and 2 blocked merges (1 sole)
	var clusterA, clusterB, clusterDet string
	for _, c := range res.Clusters {
		switch c.SampleMessage {
		case "context deadline exceeded":
			clusterA = c.ID
		case "pq: deadlock detected":
			clusterB = c.ID
		default:
			clusterDet = c.ID
		}
	}

	if got := summary.ByCluster[clusterA]; got.WastedMinutes != 8.0 || got.BlockedMerges != 2 || got.SoleBlockedMerges != 1 {
		t.Errorf("clusterA cost = %+v, want WastedMinutes=8.0 BlockedMerges=2 SoleBlockedMerges=1", got)
	}
	if got := summary.ByCluster[clusterB]; got.WastedMinutes != 2.0 || got.BlockedMerges != 1 || got.SoleBlockedMerges != 0 {
		t.Errorf("clusterB cost = %+v, want WastedMinutes=2.0 BlockedMerges=1 SoleBlockedMerges=0", got)
	}
	if got := summary.ByCluster[clusterDet]; got.WastedMinutes != 3.0 || got.BlockedMerges != 0 {
		t.Errorf("clusterDet cost = %+v, want WastedMinutes=3.0 BlockedMerges=0", got)
	}
}
