package report

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/chandanasrividya99/flakesieve/internal/blame"
	"github.com/chandanasrividya99/flakesieve/internal/classify"
	"github.com/chandanasrividya99/flakesieve/internal/cluster"
	"github.com/chandanasrividya99/flakesieve/internal/confirm"
	"github.com/chandanasrividya99/flakesieve/internal/cost"
	"github.com/chandanasrividya99/flakesieve/internal/ingest"
)

func TestRenderFormats(t *testing.T) {
	ds := ingest.BuildDataset([]ingest.Run{
		{
			ID:       "run-01",
			Duration: 2 * time.Minute,
			Failed:   1,
			TestCases: []ingest.TestCase{
				{RunID: "run-01", FullName: "pkg.TestA", Status: ingest.StatusFail, Message: "context deadline exceeded"},
			},
		},
		{
			ID:       "run-02",
			Duration: 2 * time.Minute,
			Passed:   1,
			TestCases: []ingest.TestCase{
				{RunID: "run-02", FullName: "pkg.TestA", Status: ingest.StatusPass},
			},
		},
	})
	res := cluster.Group(ds)
	cls := classify.ClassifyAll(res, ds)
	costSum := cost.Calculate(ds, res)
	blameRep := &blame.Report{
		TotalDiffs:      1,
		MatchedClusters: 1,
		Clusters: []blame.ClusterBlame{
			{
				ClusterID: res.Clusters[0].ID,
				Category:  classify.CategoryTimingAsync,
				Suspects: []blame.Suspect{
					{Path: "http.timeout", Risk: "high", Score: 0.72, Before: "30s", After: "5s", MatchedKeywords: []string{"timeout"}},
				},
			},
		},
	}

	analysis := BuildAnalysisReport("0.1.0", ds, res, cls, costSum, blameRep)

	formats := []Format{FormatTable, FormatMarkdown, FormatJSON}
	for _, f := range formats {
		t.Run("analysis_"+string(f), func(t *testing.T) {
			var buf bytes.Buffer
			if err := RenderAnalysis(&buf, analysis, f); err != nil {
				t.Fatalf("RenderAnalysis(%s) error: %v", f, err)
			}
			out := buf.String()
			if out == "" {
				t.Fatalf("empty output for format %s", f)
			}
			if f == FormatJSON {
				var parsed map[string]any
				if err := json.Unmarshal(buf.Bytes(), &parsed); err != nil {
					t.Fatalf("invalid json output: %v", err)
				}
			}
			if !strings.Contains(out, "timing_async") {
				t.Errorf("expected output to contain timing_async, got:\n%s", out)
			}
		})

		t.Run("confirm_"+string(f), func(t *testing.T) {
			var buf bytes.Buffer
			confRep := confirm.Report{
				BaseCommand:    "go test ./...",
				RunsPerMode:    3,
				ConfirmedFlaky: true,
				Verdict:        "CONFIRMED_FLAKY",
				Summary:        "Flips observed",
				ModeResults: []confirm.ModeResult{
					{Mode: confirm.ModeBaseline, Command: "go test -count=1 ./...", Runs: 3, Passed: 2, Failed: 1, PassRate: 0.67, Flaky: true},
				},
			}
			if err := RenderConfirm(&buf, confRep, f); err != nil {
				t.Fatalf("RenderConfirm(%s) error: %v", f, err)
			}
			if !strings.Contains(buf.String(), "CONFIRMED_FLAKY") {
				t.Errorf("expected CONFIRMED_FLAKY in output")
			}
		})

		t.Run("blame_"+string(f), func(t *testing.T) {
			var buf bytes.Buffer
			if err := RenderBlame(&buf, *blameRep, f); err != nil {
				t.Fatalf("RenderBlame(%s) error: %v", f, err)
			}
			if !strings.Contains(buf.String(), "http.timeout") {
				t.Errorf("expected http.timeout in output")
			}
		})
	}
}
