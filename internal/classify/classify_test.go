package classify

import (
	"testing"

	"github.com/chandanasrividya99/flakesieve/internal/cluster"
	"github.com/chandanasrividya99/flakesieve/internal/ingest"
)

func TestClassifyCategories(t *testing.T) {
	tests := []struct {
		name        string
		cluster     cluster.Cluster
		wantCat     Category
		minConf     float64
		wantEvCount int
	}{
		{
			name: "timing_async from context deadline exceeded",
			cluster: cluster.Cluster{
				ID:            "c1",
				SampleMessage: "context deadline exceeded after 5.01s waiting for worker",
			},
			wantCat:     CategoryTimingAsync,
			minConf:     0.75,
			wantEvCount: 1,
		},
		{
			name: "timing_async from data race",
			cluster: cluster.Cluster{
				ID:               "c2",
				SampleMessage:    "WARNING: DATA RACE detected in cache",
				SampleStackTrace: "Write at 0x00c000123456 by goroutine 7",
			},
			wantCat:     CategoryTimingAsync,
			minConf:     0.75,
			wantEvCount: 1,
		},
		{
			name: "shared_state from db deadlock and duplicate key",
			cluster: cluster.Cluster{
				ID:            "c3",
				SampleMessage: "pq: deadlock detected (SQLSTATE 40P01) duplicate key value violates unique constraint",
			},
			wantCat:     CategorySharedState,
			minConf:     0.85,
			wantEvCount: 2,
		},
		{
			name: "shared_state from port in use",
			cluster: cluster.Cluster{
				ID:            "c4",
				SampleMessage: "listen tcp 127.0.0.1:8080: bind: address already in use",
			},
			wantCat:     CategorySharedState,
			minConf:     0.75,
			wantEvCount: 1,
		},
		{
			name: "infra_network from TLS handshake timeout and 503",
			cluster: cluster.Cluster{
				ID:            "c5",
				SampleMessage: "dial tcp 10.0.0.5:443: TLS handshake timeout; HTTP 503 Service Unavailable",
			},
			wantCat:     CategoryInfraNetwork,
			minConf:     0.85,
			wantEvCount: 2,
		},
		{
			name: "resource_limits from OOM and exit status 137",
			cluster: cluster.Cluster{
				ID:            "c6",
				SampleMessage: "signal: killed (exit status 137): OOMKilled memory limit exceeded",
			},
			wantCat:     CategoryResourceLimits,
			minConf:     0.90,
			wantEvCount: 3,
		},
		{
			name: "test_order from explicit state pollution message",
			cluster: cluster.Cluster{
				ID:            "c7",
				SampleMessage: "state pollution detected: expected empty cache before test start",
			},
			wantCat:     CategoryTestOrder,
			minConf:     0.80,
			wantEvCount: 2,
		},
		{
			name: "unknown when no indicators match",
			cluster: cluster.Cluster{
				ID:            "c8",
				SampleMessage: "expected 42, got 41 in arithmetic assertion",
			},
			wantCat:     CategoryUnknown,
			minConf:     0.0,
			wantEvCount: 0,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := Classify(tc.cluster, nil)
			if got.Category != tc.wantCat {
				t.Errorf("Category = %q, want %q (evidence=%v)", got.Category, tc.wantCat, got.Evidence)
			}
			if got.Confidence < tc.minConf {
				t.Errorf("Confidence = %.2f, want >= %.2f", got.Confidence, tc.minConf)
			}
			if len(got.Evidence) < tc.wantEvCount {
				t.Errorf("len(Evidence) = %d (%v), want >= %d", len(got.Evidence), got.Evidence, tc.wantEvCount)
			}
		})
	}
}

func TestClassifyStructuralTestOrderDetection(t *testing.T) {
	runs := []ingest.Run{
		{
			ID: "r1",
			TestCases: []ingest.TestCase{
				{RunID: "r1", FullName: "TestSeed", Status: ingest.StatusPass},
				{RunID: "r1", FullName: "TestConsumer", Status: ingest.StatusFail, PrevTest: "TestSeed", Message: "unexpected value 99"},
			},
		},
		{
			ID: "r2",
			TestCases: []ingest.TestCase{
				{RunID: "r2", FullName: "TestSeed", Status: ingest.StatusPass},
				{RunID: "r2", FullName: "TestConsumer", Status: ingest.StatusFail, PrevTest: "TestSeed", Message: "unexpected value 99"},
			},
		},
		{
			ID: "r3",
			TestCases: []ingest.TestCase{
				{RunID: "r3", FullName: "TestConsumer", Status: ingest.StatusPass, PrevTest: ""},
				{RunID: "r3", FullName: "TestSeed", Status: ingest.StatusPass, PrevTest: "TestConsumer"},
			},
		},
	}

	ds := ingest.BuildDataset(runs)
	c := cluster.Cluster{
		ID:            "order-1",
		AffectedTests: []string{"TestConsumer"},
		SampleMessage: "unexpected value 99",
	}

	got := Classify(c, ds)
	if got.Category != CategoryTestOrder {
		t.Fatalf("Category = %q, want %q (evidence=%v)", got.Category, CategoryTestOrder, got.Evidence)
	}
	if len(got.Evidence) == 0 {
		t.Fatalf("expected grounded order_dependency evidence")
	}
}
