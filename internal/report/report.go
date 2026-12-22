package report

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/chandanasrividya99/flakesieve/internal/blame"
	"github.com/chandanasrividya99/flakesieve/internal/classify"
	"github.com/chandanasrividya99/flakesieve/internal/cluster"
	"github.com/chandanasrividya99/flakesieve/internal/confirm"
	"github.com/chandanasrividya99/flakesieve/internal/cost"
	"github.com/chandanasrividya99/flakesieve/internal/ingest"
)

// Format controls report serialization.
type Format string

const (
	FormatTable    Format = "table"
	FormatMarkdown Format = "md"
	FormatJSON     Format = "json"
)

// ParseFormat validates and normalizes a report output format string.
func ParseFormat(raw string) (Format, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "table":
		return FormatTable, nil
	case "md", "markdown":
		return FormatMarkdown, nil
	case "json":
		return FormatJSON, nil
	default:
		return "", fmt.Errorf("unsupported format %q (valid: table, md, json)", raw)
	}
}

// SummaryMetrics holds top-level dataset and clustering summary numbers.
type SummaryMetrics struct {
	Headline           string  `json:"headline"`
	TotalRuns          int     `json:"total_runs"`
	FailedRuns         int     `json:"failed_runs"`
	TotalTestCases     int     `json:"total_test_cases"`
	TotalFailures      int     `json:"total_failures"`
	RootCauseClusters  int     `json:"root_cause_clusters"`
	FlakyTests         int     `json:"flaky_tests"`
	TotalWastedMinutes float64 `json:"total_wasted_minutes"`
	TotalWastedHours   float64 `json:"total_wasted_hours"`
	BlockedMerges      int     `json:"blocked_merges"`
}

// ClusterDetail combines clustering, classification, cost, and optional blame suspects.
type ClusterDetail struct {
	Cluster        cluster.Cluster         `json:"cluster"`
	Classification classify.Classification `json:"classification"`
	Cost           cost.ClusterCost        `json:"cost"`
	Suspects       []blame.Suspect         `json:"suspects,omitempty"`
}

// AnalysisReport is the complete report produced by `flakesieve analyze`.
type AnalysisReport struct {
	Tool       string               `json:"tool"`
	Version    string               `json:"version"`
	Summary    SummaryMetrics       `json:"summary"`
	Clusters   []ClusterDetail      `json:"clusters"`
	FlakyTests []ingest.TestHistory `json:"flaky_tests,omitempty"`
	Cost       cost.Summary         `json:"cost"`
	Blame      *blame.Report        `json:"blame,omitempty"`
}

// BuildAnalysisReport assembles all analysis outputs into a single deterministic report.
func BuildAnalysisReport(
	version string,
	ds *ingest.Dataset,
	res cluster.Result,
	cls map[string]classify.Classification,
	costSummary cost.Summary,
	blameRep *blame.Report,
) AnalysisReport {
	blameByCluster := make(map[string][]blame.Suspect)
	if blameRep != nil {
		for _, cb := range blameRep.Clusters {
			blameByCluster[cb.ClusterID] = cb.Suspects
		}
	}

	details := make([]ClusterDetail, 0, len(res.Clusters))
	for _, c := range res.Clusters {
		details = append(details, ClusterDetail{
			Cluster:        c,
			Classification: cls[c.ID],
			Cost:           costSummary.ByCluster[c.ID],
			Suspects:       blameByCluster[c.ID],
		})
	}

	var flakyTests []ingest.TestHistory
	if ds != nil {
		for _, h := range ds.Histories {
			if h.IsFlaky {
				flakyTests = append(flakyTests, *h)
			}
		}
		sort.Slice(flakyTests, func(i, j int) bool {
			if flakyTests[i].Flips != flakyTests[j].Flips {
				return flakyTests[i].Flips > flakyTests[j].Flips
			}
			if flakyTests[i].Failures != flakyTests[j].Failures {
				return flakyTests[i].Failures > flakyTests[j].Failures
			}
			return flakyTests[i].FullName < flakyTests[j].FullName
		})
	}

	totalRuns := 0
	totalCases := 0
	flakyCount := 0
	if ds != nil {
		totalRuns = len(ds.Runs)
		totalCases = ds.TotalTestCases
		flakyCount = ds.FlakyTests
	}

	return AnalysisReport{
		Tool:    "flakesieve",
		Version: version,
		Summary: SummaryMetrics{
			Headline:           res.Summary,
			TotalRuns:          totalRuns,
			FailedRuns:         costSummary.FailedRuns,
			TotalTestCases:     totalCases,
			TotalFailures:      res.TotalFailures,
			RootCauseClusters:  len(res.Clusters),
			FlakyTests:         flakyCount,
			TotalWastedMinutes: costSummary.TotalWastedMinutes,
			TotalWastedHours:   costSummary.TotalWastedHours,
			BlockedMerges:      costSummary.BlockedMerges,
		},
		Clusters:   details,
		FlakyTests: flakyTests,
		Cost:       costSummary,
		Blame:      blameRep,
	}
}

// RenderAnalysis writes an AnalysisReport in table, md, or json format.
func RenderAnalysis(w io.Writer, rep AnalysisReport, format Format) error {
	switch format {
	case FormatJSON:
		return writeJSON(w, rep)
	case FormatMarkdown:
		return renderAnalysisMarkdown(w, rep)
	case FormatTable:
		return renderAnalysisTable(w, rep)
	default:
		return fmt.Errorf("unsupported format %q", format)
	}
}

// RenderConfirm writes a confirm.Report in table, md, or json format.
func RenderConfirm(w io.Writer, rep confirm.Report, format Format) error {
	switch format {
	case FormatJSON:
		return writeJSON(w, rep)
	case FormatMarkdown:
		return renderConfirmMarkdown(w, rep)
	case FormatTable:
		return renderConfirmTable(w, rep)
	default:
		return fmt.Errorf("unsupported format %q", format)
	}
}

// RenderBlame writes a blame.Report in table, md, or json format.
func RenderBlame(w io.Writer, rep blame.Report, format Format) error {
	switch format {
	case FormatJSON:
		return writeJSON(w, rep)
	case FormatMarkdown:
		return renderBlameMarkdown(w, rep)
	case FormatTable:
		return renderBlameTable(w, rep)
	default:
		return fmt.Errorf("unsupported format %q", format)
	}
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}

func renderAnalysisTable(w io.Writer, rep AnalysisReport) error {
	fmt.Fprintf(w, "FlakeSieve v%s — Analysis Report\n", rep.Version)
	fmt.Fprintf(w, "Summary: %s | Runs: %d (%d failed) | Flaky Tests: %d | Wasted CI: %.2fm (%.3fh) | Blocked Merges: %d\n\n",
		rep.Summary.Headline,
		rep.Summary.TotalRuns,
		rep.Summary.FailedRuns,
		rep.Summary.FlakyTests,
		rep.Summary.TotalWastedMinutes,
		rep.Summary.TotalWastedHours,
		rep.Summary.BlockedMerges,
	)

	if len(rep.Clusters) == 0 {
		fmt.Fprintln(w, "No test failures found.")
		return nil
	}

	tw := tabwriter.NewWriter(w, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "CLUSTER\tCOUNT\tCATEGORY\tCONF\tTESTS\tWASTED(m)\tBLOCKED\tEVIDENCE")
	for _, d := range rep.Clusters {
		ev := strings.Join(d.Classification.Evidence, ", ")
		if ev == "" {
			ev = "-"
		}
		fmt.Fprintf(tw, "%s\t%d\t%s\t%.0f%%\t%d\t%.2f\t%d\t%s\n",
			d.Cluster.ID,
			d.Cluster.Count,
			d.Classification.Category,
			d.Classification.Confidence*100,
			len(d.Cluster.AffectedTests),
			d.Cost.WastedMinutes,
			d.Cost.BlockedMerges,
			truncateText(ev, 70),
		)
	}
	if err := tw.Flush(); err != nil {
		return err
	}

	fmt.Fprintln(w)
	for i, d := range rep.Clusters {
		fmt.Fprintf(w, "[%d] Cluster %s (%s, confidence %.0f%%, %d occurrences)\n",
			i+1, d.Cluster.ID, d.Classification.Category, d.Classification.Confidence*100, d.Cluster.Count)
		fmt.Fprintf(w, "    Affected Tests: %s\n", strings.Join(d.Cluster.AffectedTests, ", "))
		fmt.Fprintf(w, "    Sample Error:   %s\n", truncateText(singleLine(d.Cluster.SampleMessage), 110))
		if len(d.Classification.Evidence) > 0 {
			fmt.Fprintf(w, "    Evidence:       %s\n", strings.Join(d.Classification.Evidence, " | "))
		}
		fmt.Fprintf(w, "    CI Cost:        %.2f min (%.1f%% of waste), %d blocked merge(s)\n",
			d.Cost.WastedMinutes, d.Cost.ShareOfWastePct, d.Cost.BlockedMerges)
		if len(d.Suspects) > 0 {
			top := d.Suspects[0]
			fmt.Fprintf(w, "    Drift Suspect:  %s [%s risk, score %.2f] (%s -> %s) matched: %s\n",
				top.Path, top.Risk, top.Score, top.Before, top.After, strings.Join(top.MatchedKeywords, ", "))
		}
	}

	if len(rep.FlakyTests) > 0 {
		fmt.Fprintln(w, "\nFlaky Test Flip History:")
		tw2 := tabwriter.NewWriter(w, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw2, "TEST\tRUNS\tPASS\tFAIL\tFLIPS\tFAIL RATE")
		for _, h := range rep.FlakyTests {
			fmt.Fprintf(tw2, "%s\t%d\t%d\t%d\t%d\t%.1f%%\n",
				h.FullName, h.TotalRuns, h.Passes, h.Failures, h.Flips, h.FailureRate*100)
		}
		if err := tw2.Flush(); err != nil {
			return err
		}
	}

	return nil
}

func renderAnalysisMarkdown(w io.Writer, rep AnalysisReport) error {
	fmt.Fprintf(w, "# FlakeSieve Analysis Report (`v%s`)\n\n", rep.Version)
	fmt.Fprintf(w, "**Headline:** `%s`\n\n", rep.Summary.Headline)
	fmt.Fprintln(w, "| Metric | Value |")
	fmt.Fprintln(w, "| --- | --- |")
	fmt.Fprintf(w, "| Total Runs | %d (%d failed) |\n", rep.Summary.TotalRuns, rep.Summary.FailedRuns)
	fmt.Fprintf(w, "| Total Test Executions | %d |\n", rep.Summary.TotalTestCases)
	fmt.Fprintf(w, "| Total Failures | %d |\n", rep.Summary.TotalFailures)
	fmt.Fprintf(w, "| Root-Cause Clusters | %d |\n", rep.Summary.RootCauseClusters)
	fmt.Fprintf(w, "| Flaky Tests Detected | %d |\n", rep.Summary.FlakyTests)
	fmt.Fprintf(w, "| Wasted CI Time | %.2f min (%.3f hr) |\n", rep.Summary.TotalWastedMinutes, rep.Summary.TotalWastedHours)
	fmt.Fprintf(w, "| Estimated Blocked Merges | %d |\n\n", rep.Summary.BlockedMerges)

	if len(rep.Clusters) == 0 {
		fmt.Fprintln(w, "_No test failures found._")
		return nil
	}

	fmt.Fprintln(w, "## Root-Cause Clusters")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "| Cluster ID | Occurrences | Category | Confidence | Affected Tests | Wasted CI (min) | Blocked Merges | Evidence |")
	fmt.Fprintln(w, "| --- | ---: | --- | ---: | ---: | ---: | ---: | --- |")
	for _, d := range rep.Clusters {
		ev := strings.Join(d.Classification.Evidence, ", ")
		if ev == "" {
			ev = "-"
		}
		fmt.Fprintf(w, "| `%s` | %d | `%s` | %.0f%% | %d | %.2f | %d | %s |\n",
			d.Cluster.ID,
			d.Cluster.Count,
			d.Classification.Category,
			d.Classification.Confidence*100,
			len(d.Cluster.AffectedTests),
			d.Cost.WastedMinutes,
			d.Cost.BlockedMerges,
			escapeMD(ev),
		)
	}

	fmt.Fprintln(w)
	for i, d := range rep.Clusters {
		fmt.Fprintf(w, "### %d. Cluster `%s` — `%s` (%.0f%% confidence)\n\n",
			i+1, d.Cluster.ID, d.Classification.Category, d.Classification.Confidence*100)
		fmt.Fprintf(w, "- **Occurrences:** %d across %d run(s)\n", d.Cluster.Count, len(d.Cluster.AffectedRuns))
		fmt.Fprintf(w, "- **Affected Tests:** %s\n", formatCodeList(d.Cluster.AffectedTests))
		fmt.Fprintf(w, "- **Evidence:** %s\n", formatCodeList(d.Classification.Evidence))
		fmt.Fprintf(w, "- **CI Cost:** %.2f min (%.1f%% of total waste), %d estimated blocked merge(s)\n",
			d.Cost.WastedMinutes, d.Cost.ShareOfWastePct, d.Cost.BlockedMerges)
		fmt.Fprintf(w, "- **Sample Error:** `%s`\n", escapeMD(singleLine(d.Cluster.SampleMessage)))
		if len(d.Suspects) > 0 {
			fmt.Fprintln(w, "- **DriftSieve Config Suspects:**")
			for _, s := range d.Suspects {
				fmt.Fprintf(w, "  - `%s` (`%s` risk, score `%.2f`): `%s` → `%s` (keywords: %s)\n",
					s.Path, s.Risk, s.Score, s.Before, s.After, formatCodeList(s.MatchedKeywords))
			}
		}
		fmt.Fprintln(w)
	}

	if len(rep.FlakyTests) > 0 {
		fmt.Fprintln(w, "## Flaky Test History")
		fmt.Fprintln(w)
		fmt.Fprintln(w, "| Test | Runs | Passes | Failures | Flips | Failure Rate |")
		fmt.Fprintln(w, "| --- | ---: | ---: | ---: | ---: | ---: |")
		for _, h := range rep.FlakyTests {
			fmt.Fprintf(w, "| `%s` | %d | %d | %d | %d | %.1f%% |\n",
				escapeMD(h.FullName), h.TotalRuns, h.Passes, h.Failures, h.Flips, h.FailureRate*100)
		}
	}

	return nil
}

func renderConfirmTable(w io.Writer, rep confirm.Report) error {
	fmt.Fprintf(w, "FlakeSieve Perturbation Confirmation\n")
	fmt.Fprintf(w, "Command: %s\n", rep.BaseCommand)
	fmt.Fprintf(w, "Verdict: %s (Confirmed Flaky: %v)\n", rep.Verdict, rep.ConfirmedFlaky)
	fmt.Fprintf(w, "Summary: %s\n\n", rep.Summary)

	tw := tabwriter.NewWriter(w, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "MODE\tRUNS\tPASS\tFAIL\tPASS RATE\tFLAKY\tAVG DUR\tCOMMAND")
	for _, mr := range rep.ModeResults {
		cmdDisplay := mr.Command
		if len(mr.Env) > 0 {
			cmdDisplay = strings.Join(mr.Env, " ") + " " + cmdDisplay
		}
		fmt.Fprintf(tw, "%s\t%d\t%d\t%d\t%.0f%%\t%v\t%s\t%s\n",
			mr.Mode,
			mr.Runs,
			mr.Passed,
			mr.Failed,
			mr.PassRate*100,
			mr.Flaky,
			mr.AvgDuration.Round(time.Millisecond),
			truncateText(cmdDisplay, 60),
		)
	}
	return tw.Flush()
}

func renderConfirmMarkdown(w io.Writer, rep confirm.Report) error {
	fmt.Fprintln(w, "# FlakeSieve Perturbation Confirmation")
	fmt.Fprintln(w)
	fmt.Fprintf(w, "- **Command:** `%s`\n", rep.BaseCommand)
	fmt.Fprintf(w, "- **Verdict:** `%s`\n", rep.Verdict)
	fmt.Fprintf(w, "- **Confirmed Flaky:** `%v`\n", rep.ConfirmedFlaky)
	fmt.Fprintf(w, "- **Summary:** %s\n\n", rep.Summary)

	fmt.Fprintln(w, "| Mode | Runs | Pass | Fail | Pass Rate | Flaky | Avg Duration | Effective Command |")
	fmt.Fprintln(w, "| --- | ---: | ---: | ---: | ---: | --- | ---: | --- |")
	for _, mr := range rep.ModeResults {
		cmdDisplay := mr.Command
		if len(mr.Env) > 0 {
			cmdDisplay = strings.Join(mr.Env, " ") + " " + cmdDisplay
		}
		fmt.Fprintf(w, "| `%s` | %d | %d | %d | %.0f%% | %v | %s | `%s` |\n",
			mr.Mode, mr.Runs, mr.Passed, mr.Failed, mr.PassRate*100, mr.Flaky,
			mr.AvgDuration.Round(time.Millisecond), escapeMD(cmdDisplay))
	}
	return nil
}

func renderBlameTable(w io.Writer, rep blame.Report) error {
	fmt.Fprintf(w, "FlakeSieve DriftSieve Correlation\n")
	if rep.DriftSource != "" || rep.DriftTarget != "" {
		fmt.Fprintf(w, "Drift Scope: %s -> %s | Total Diffs: %d | Matched Clusters: %d/%d\n\n",
			rep.DriftSource, rep.DriftTarget, rep.TotalDiffs, rep.MatchedClusters, len(rep.Clusters))
	} else {
		fmt.Fprintf(w, "Total Diffs: %d | Matched Clusters: %d/%d\n\n",
			rep.TotalDiffs, rep.MatchedClusters, len(rep.Clusters))
	}

	tw := tabwriter.NewWriter(w, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "CLUSTER\tCATEGORY\tSCORE\tRISK\tCONFIG PATH\tCHANGE\tMATCHED KEYWORDS")
	rows := 0
	for _, cb := range rep.Clusters {
		if len(cb.Suspects) == 0 {
			fmt.Fprintf(tw, "%s\t%s\t-\t-\t(no correlated config diff)\t-\t-\n", cb.ClusterID, cb.Category)
			rows++
			continue
		}
		for _, s := range cb.Suspects {
			change := "-"
			if s.Before != "" || s.After != "" {
				change = fmt.Sprintf("%s -> %s", s.Before, s.After)
			}
			fmt.Fprintf(tw, "%s\t%s\t%.2f\t%s\t%s\t%s\t%s\n",
				cb.ClusterID, cb.Category, s.Score, s.Risk, s.Path, truncateText(change, 28), strings.Join(s.MatchedKeywords, ", "))
			rows++
		}
	}
	if rows == 0 {
		fmt.Fprintln(w, "No clusters to correlate.")
		return nil
	}
	return tw.Flush()
}

func renderBlameMarkdown(w io.Writer, rep blame.Report) error {
	fmt.Fprintln(w, "# FlakeSieve DriftSieve Correlation")
	fmt.Fprintln(w)
	if rep.DriftSource != "" || rep.DriftTarget != "" {
		fmt.Fprintf(w, "- **Drift Scope:** `%s` → `%s`\n", rep.DriftSource, rep.DriftTarget)
	}
	fmt.Fprintf(w, "- **Total Config Diffs:** %d\n", rep.TotalDiffs)
	fmt.Fprintf(w, "- **Matched Clusters:** %d / %d\n\n", rep.MatchedClusters, len(rep.Clusters))

	fmt.Fprintln(w, "| Cluster | Category | Score | Risk | Config Path | Change | Matched Keywords |")
	fmt.Fprintln(w, "| --- | --- | ---: | --- | --- | --- | --- |")
	for _, cb := range rep.Clusters {
		if len(cb.Suspects) == 0 {
			fmt.Fprintf(w, "| `%s` | `%s` | - | - | _none_ | - | - |\n", cb.ClusterID, cb.Category)
			continue
		}
		for _, s := range cb.Suspects {
			change := "-"
			if s.Before != "" || s.After != "" {
				change = fmt.Sprintf("`%s` → `%s`", escapeMD(s.Before), escapeMD(s.After))
			}
			fmt.Fprintf(w, "| `%s` | `%s` | %.2f | `%s` | `%s` | %s | %s |\n",
				cb.ClusterID, cb.Category, s.Score, s.Risk, escapeMD(s.Path), change, formatCodeList(s.MatchedKeywords))
		}
	}
	return nil
}

func singleLine(s string) string {
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	return strings.TrimSpace(s)
}

func truncateText(s string, max int) string {
	if len(s) <= max {
		return s
	}
	if max <= 3 {
		return s[:max]
	}
	return s[:max-3] + "..."
}

func escapeMD(s string) string {
	return strings.ReplaceAll(s, "|", `\|`)
}

func formatCodeList(items []string) string {
	if len(items) == 0 {
		return "_none_"
	}
	out := make([]string, len(items))
	for i, item := range items {
		out[i] = "`" + escapeMD(item) + "`"
	}
	return strings.Join(out, ", ")
}
