package blame

import (
	"strings"
	"testing"

	"github.com/chandanasrividya99/flakesieve/internal/classify"
	"github.com/chandanasrividya99/flakesieve/internal/cluster"
)

func TestParseDriftReportAndCorrelate(t *testing.T) {
	driftJSON := `{
  "tool": "driftsieve",
  "source": "staging",
  "target": "prod",
  "diffs": [
    {
      "id": "d1",
      "path": "db.pool.max_open_conns",
      "file": "config/db.yaml",
      "risk": "high",
      "before": "50",
      "after": "5",
      "reason": "Connection pool reduced, risking deadlock"
    },
    {
      "id": "d2",
      "path": "worker.resources.limits.memory",
      "file": "deploy/worker.yaml",
      "risk": "critical",
      "before": "2Gi",
      "after": "256Mi",
      "reason": "Memory limit reduced, OOM risk"
    },
    {
      "id": "d3",
      "path": "ui.theme.color",
      "file": "config/ui.json",
      "risk": "low",
      "before": "blue",
      "after": "green",
      "reason": "Cosmetic change"
    }
  ]
}`

	drift, err := ParseDriftReport(strings.NewReader(driftJSON))
	if err != nil {
		t.Fatalf("ParseDriftReport error: %v", err)
	}
	if len(drift.Diffs) != 3 {
		t.Fatalf("len(Diffs) = %d, want 3", len(drift.Diffs))
	}

	clusters := []cluster.Cluster{
		{
			ID:            "c-db",
			Count:         5,
			Signature:     "msg:pq: deadlock detected on db pool",
			SampleMessage: "pq: deadlock detected on db pool",
		},
		{
			ID:            "c-oom",
			Count:         3,
			Signature:     "msg:signal: killed exit status 137 OOMKilled memory limit exceeded",
			SampleMessage: "signal: killed exit status 137 OOMKilled memory limit exceeded",
		},
	}
	cls := map[string]classify.Classification{
		"c-db": {
			Category: classify.CategorySharedState,
			Evidence: []string{"deadlock detected"},
		},
		"c-oom": {
			Category: classify.CategoryResourceLimits,
			Evidence: []string{"OOMKilled", "exit status 137", "memory limit exceeded"},
		},
	}

	rep := Correlate(clusters, cls, drift, Options{MinRisk: "medium"})
	if rep.MatchedClusters != 2 {
		t.Fatalf("MatchedClusters = %d, want 2", rep.MatchedClusters)
	}

	tests := []struct {
		idx      int
		wantPath string
	}{
		{0, "db.pool.max_open_conns"},
		{1, "worker.resources.limits.memory"},
	}
	for _, tc := range tests {
		cb := rep.Clusters[tc.idx]
		if len(cb.Suspects) == 0 {
			t.Fatalf("cluster %s had no suspects", cb.ClusterID)
		}
		if cb.Suspects[0].Path != tc.wantPath {
			t.Errorf("cluster %s top suspect = %q, want %q", cb.ClusterID, cb.Suspects[0].Path, tc.wantPath)
		}
		if len(cb.Suspects[0].MatchedKeywords) == 0 {
			t.Errorf("cluster %s top suspect missing matched keywords", cb.ClusterID)
		}
		for _, s := range cb.Suspects {
			if s.Path == "ui.theme.color" {
				t.Errorf("low-risk unrelated diff ui.theme.color should not correlate")
			}
		}
	}
}
