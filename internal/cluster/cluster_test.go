package cluster

import (
	"testing"

	"github.com/chandanasrividya99/flakesieve/internal/ingest"
)

func TestNormalize(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "strips iso timestamp uuid hex addr duration",
			in:   "2026-12-22T14:32:10.123Z uuid=550e8400-e29b-41d4-a716-446655440000 ptr=0xc0001a2b3c timed out after 5.012s",
			want: "<TIMESTAMP> uuid=<UUID> ptr=<HEX> timed out after <DURATION>",
		},
		{
			name: "strips temp path pid port goroutine while preserving go source file line",
			in:   "goroutine 42 [running]: file /tmp/test-98123/db.sqlite pid=9912 dial 127.0.0.1:54321 at worker.go:142 +0x1a4",
			want: "goroutine <ID> [running]: file <TMP_PATH> pid=<PID> dial <ADDR>:<PORT> at worker.go:142 +<HEX>",
		},
		{
			name: "preserves HTTP 503 and exit code 137",
			in:   "HTTP 503 Service Unavailable; exit status 137 on port 48291",
			want: "HTTP 503 Service Unavailable; exit status 137 on port <PORT>",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := Normalize(tc.in)
			if got != tc.want {
				t.Errorf("Normalize()\n got: %q\nwant: %q", got, tc.want)
			}
		})
	}
}

func TestGroupClustersIdenticalRootCauses(t *testing.T) {
	runs := []ingest.Run{
		{
			ID:     "run-01",
			Failed: 3,
			TestCases: []ingest.TestCase{
				{
					RunID:       "run-01",
					FullName:    "pkg.TestA",
					Status:      ingest.StatusFail,
					FailureType: "TimeoutError",
					Message:     "2026-12-20T09:00:01Z context deadline exceeded after 5.01s",
					StackTrace:  "goroutine 10 [running]:\nworker.go:42 +0x1a\nworker_test.go:11",
				},
				{
					RunID:       "run-01",
					FullName:    "pkg.TestB",
					Status:      ingest.StatusFail,
					FailureType: "TimeoutError",
					Message:     "2026-12-20T09:05:44Z context deadline exceeded after 5.29s",
					StackTrace:  "goroutine 88 [running]:\nworker.go:42 +0x2b\nother_test.go:99",
				},
				{
					RunID:       "run-01",
					FullName:    "pkg.TestC",
					Status:      ingest.StatusFail,
					FailureType: "SQLError",
					Message:     "pq: deadlock detected on 127.0.0.1:54321 pid=1001",
					StackTrace:  "db/pool.go:88 +0x10",
				},
			},
		},
		{
			ID:     "run-02",
			Passed: 3,
			TestCases: []ingest.TestCase{
				{RunID: "run-02", FullName: "pkg.TestA", Status: ingest.StatusPass},
				{RunID: "run-02", FullName: "pkg.TestB", Status: ingest.StatusPass},
				{RunID: "run-02", FullName: "pkg.TestC", Status: ingest.StatusPass},
			},
		},
	}

	ds := ingest.BuildDataset(runs)
	res := Group(ds)

	if res.TotalFailures != 3 {
		t.Fatalf("TotalFailures = %d, want 3", res.TotalFailures)
	}
	if len(res.Clusters) != 2 {
		t.Fatalf("len(Clusters) = %d, want 2", len(res.Clusters))
	}
	if res.Summary != "3 failures → 2 root causes" {
		t.Errorf("Summary = %q, want %q", res.Summary, "3 failures → 2 root causes")
	}
	if res.Clusters[0].Count != 2 || len(res.Clusters[0].AffectedTests) != 2 {
		t.Errorf("top cluster = %+v, want count=2, affected=2", res.Clusters[0])
	}
	if res.Clusters[0].FlakyTestCount != 2 {
		t.Errorf("FlakyTestCount = %d, want 2", res.Clusters[0].FlakyTestCount)
	}
}
