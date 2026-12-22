package cost

import (
	"math"
	"time"

	"github.com/chandanasrividya99/flakesieve/internal/cluster"
	"github.com/chandanasrividya99/flakesieve/internal/ingest"
)

// ClusterCost attributes wasted CI time and estimated blocked merges to a single cluster.
type ClusterCost struct {
	ClusterID          string        `json:"cluster_id"`
	WastedDuration     time.Duration `json:"wasted_duration_ns"`
	WastedMinutes      float64       `json:"wasted_minutes"`
	WastedHours        float64       `json:"wasted_hours"`
	DirectTestDuration time.Duration `json:"direct_test_duration_ns"`
	FailedRuns         int           `json:"failed_runs"`
	BlockedMerges      int           `json:"blocked_merges"`
	SoleBlockedMerges  int           `json:"sole_blocked_merges"`
	ShareOfWastePct    float64       `json:"share_of_waste_pct"`
}

// Summary holds overall and per-cluster CI cost attribution metrics.
type Summary struct {
	TotalRuns           int                    `json:"total_runs"`
	FailedRuns          int                    `json:"failed_runs"`
	TotalRunDuration    time.Duration          `json:"total_run_duration_ns"`
	TotalWastedDuration time.Duration          `json:"total_wasted_duration_ns"`
	TotalWastedMinutes  float64                `json:"total_wasted_minutes"`
	TotalWastedHours    float64                `json:"total_wasted_hours"`
	BlockedMerges       int                    `json:"blocked_merges"`
	ByCluster           map[string]ClusterCost `json:"by_cluster"`
}

// Calculate computes wasted CI minutes/hours and estimated blocked merges per cluster and overall.
//
// Wasted CI time is the sum of durations of failing runs (which require CI retries). When multiple
// clusters fail within the same run, that run's wasted duration is attributed proportionally to
// each cluster's failure count in that run so per-cluster waste sums cleanly to overall waste.
//
// Estimated blocked merges count runs where flaky clusters caused an otherwise-passing suite to
// fail (i.e., every failure in the run belongs to a flaky cluster and zero non-flaky failures occurred).
func Calculate(ds *ingest.Dataset, res cluster.Result) Summary {
	summary := Summary{
		ByCluster: make(map[string]ClusterCost, len(res.Clusters)),
	}
	if ds == nil {
		return summary
	}

	summary.TotalRuns = len(ds.Runs)

	// Map each cluster ID to whether it is flaky and index its occurrences per run.
	clusterFlaky := make(map[string]bool, len(res.Clusters))
	runClusterCounts := make(map[string]map[string]int) // runID -> clusterID -> failure count
	directDur := make(map[string]time.Duration, len(res.Clusters))

	for _, c := range res.Clusters {
		clusterFlaky[c.ID] = c.FlakyTestCount > 0
		summary.ByCluster[c.ID] = ClusterCost{ClusterID: c.ID}
		for _, occ := range c.Occurrences {
			directDur[c.ID] += occ.Duration
			if runClusterCounts[occ.RunID] == nil {
				runClusterCounts[occ.RunID] = make(map[string]int)
			}
			runClusterCounts[occ.RunID][c.ID]++
		}
	}

	for _, run := range ds.Runs {
		summary.TotalRunDuration += run.Duration
		if !run.HasFailures() {
			continue
		}

		summary.FailedRuns++
		summary.TotalWastedDuration += run.Duration

		cCounts := runClusterCounts[run.ID]
		totalInRun := 0
		allFlaky := len(cCounts) > 0
		for cid, cnt := range cCounts {
			totalInRun += cnt
			if !clusterFlaky[cid] {
				allFlaky = false
			}
		}

		if allFlaky {
			summary.BlockedMerges++
		}

		for cid, cnt := range cCounts {
			cc := summary.ByCluster[cid]
			cc.FailedRuns++
			if totalInRun > 0 {
				share := float64(cnt) / float64(totalInRun)
				cc.WastedDuration += time.Duration(math.Round(float64(run.Duration) * share))
			}
			if allFlaky {
				cc.BlockedMerges++
				if len(cCounts) == 1 {
					cc.SoleBlockedMerges++
				}
			}
			summary.ByCluster[cid] = cc
		}
	}

	summary.TotalWastedMinutes = round2(summary.TotalWastedDuration.Minutes())
	summary.TotalWastedHours = round3(summary.TotalWastedDuration.Hours())

	for cid, cc := range summary.ByCluster {
		cc.DirectTestDuration = directDur[cid]
		cc.WastedMinutes = round2(cc.WastedDuration.Minutes())
		cc.WastedHours = round3(cc.WastedDuration.Hours())
		if summary.TotalWastedDuration > 0 {
			cc.ShareOfWastePct = round1(100.0 * float64(cc.WastedDuration) / float64(summary.TotalWastedDuration))
		}
		summary.ByCluster[cid] = cc
	}

	return summary
}

func round1(v float64) float64 { return math.Round(v*10) / 10 }
func round2(v float64) float64 { return math.Round(v*100) / 100 }
func round3(v float64) float64 { return math.Round(v*1000) / 1000 }
