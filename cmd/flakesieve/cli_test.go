package main

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chandanasrividya99/flakesieve/internal/report"
)

func TestCLIAnalyzeTestdata(t *testing.T) {
	runsDir := filepath.Join("..", "..", "testdata", "runs")
	driftPath := filepath.Join("..", "..", "testdata", "driftsieve.json")

	tests := []struct {
		name     string
		args     []string
		wantCode int
		wantSubs []string
	}{
		{
			name:     "analyze table with drift report",
			args:     []string{"analyze", runsDir, "--drift-report", driftPath, "--format", "table"},
			wantCode: 0,
			wantSubs: []string{"4 root causes", "timing_async", "shared_state", "infra_network", "resource_limits"},
		},
		{
			name:     "analyze markdown",
			args:     []string{"analyze", "--format", "md", "--drift-report", driftPath, runsDir},
			wantCode: 0,
			wantSubs: []string{"# FlakeSieve Analysis Report", "DriftSieve Config Suspects", "db.pool.max_open_conns"},
		},
		{
			name:     "blame subcommand table",
			args:     []string{"blame", runsDir, "--drift-report", driftPath, "--format", "table"},
			wantCode: 0,
			wantSubs: []string{"settlement.worker.request_timeout", "db.pool.max_open_conns", "gateway.upstream.tls_handshake_timeout", "worker.resources.limits.memory"},
		},
		{
			name:     "confirm subcommand with deterministic shell command",
			args:     []string{"confirm", "--cmd", "true", "--runs", "2", "--modes", "baseline,throttle", "--format", "json"},
			wantCode: 0,
			wantSubs: []string{`"verdict": "CONSISTENT_PASS"`, `"confirmed_flaky": false`},
		},
		{
			name:     "version subcommand",
			args:     []string{"version"},
			wantCode: 0,
			wantSubs: []string{"flakesieve v0.1.0"},
		},
		{
			name:     "missing args returns exit code 2",
			args:     []string{"analyze"},
			wantCode: 2,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var out, errBuf bytes.Buffer
			code := run(tc.args, &out, &errBuf)
			if code != tc.wantCode {
				t.Fatalf("exit code = %d, want %d\nstdout:\n%s\nstderr:\n%s", code, tc.wantCode, out.String(), errBuf.String())
			}
			for _, sub := range tc.wantSubs {
				if !strings.Contains(out.String(), sub) {
					t.Errorf("stdout missing %q\ngot:\n%s", sub, out.String())
				}
			}
		})
	}
}

func TestCLIAnalyzeJSONSchemaAndCounts(t *testing.T) {
	runsDir := filepath.Join("..", "..", "testdata", "runs")
	driftPath := filepath.Join("..", "..", "testdata", "driftsieve.json")

	var out, errBuf bytes.Buffer
	code := run([]string{"analyze", runsDir, "--drift-report", driftPath, "--format", "json"}, &out, &errBuf)
	if code != 0 {
		t.Fatalf("exit code = %d, stderr: %s", code, errBuf.String())
	}

	var rep report.AnalysisReport
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("unmarshal json report: %v", err)
	}

	if rep.Summary.TotalRuns != 6 {
		t.Errorf("TotalRuns = %d, want 6", rep.Summary.TotalRuns)
	}
	if rep.Summary.RootCauseClusters != 4 {
		t.Errorf("RootCauseClusters = %d, want 4", rep.Summary.RootCauseClusters)
	}
	if rep.Summary.BlockedMerges != 5 {
		t.Errorf("BlockedMerges = %d, want 5", rep.Summary.BlockedMerges)
	}
	if rep.Blame == nil || rep.Blame.MatchedClusters != 4 {
		t.Errorf("Blame.MatchedClusters = %+v, want 4", rep.Blame)
	}
}
