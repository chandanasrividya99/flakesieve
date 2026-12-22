package blame

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"regexp"
	"sort"
	"strings"

	"github.com/chandanasrividya99/flakesieve/internal/classify"
	"github.com/chandanasrividya99/flakesieve/internal/cluster"
)

// DriftReport represents the JSON output from `driftsieve diff --format json`.
type DriftReport struct {
	Tool        string       `json:"tool,omitempty"`
	Version     string       `json:"version,omitempty"`
	Source      string       `json:"source,omitempty"`
	Target      string       `json:"target,omitempty"`
	GeneratedAt string       `json:"generated_at,omitempty"`
	Diffs       []ConfigDiff `json:"diffs"`
}

// ConfigDiff represents a single configuration drift item from DriftSieve.
type ConfigDiff struct {
	ID         string `json:"id,omitempty"`
	Path       string `json:"path"`
	File       string `json:"file,omitempty"`
	Category   string `json:"category,omitempty"`
	Risk       string `json:"risk"`
	RiskScore  int    `json:"risk_score,omitempty"`
	ChangeType string `json:"change_type,omitempty"`
	Before     string `json:"before,omitempty"`
	After      string `json:"after,omitempty"`
	Reason     string `json:"reason,omitempty"`
}

// Options configures DriftSieve correlation filtering.
type Options struct {
	MinRisk string // "low", "medium", "high", "critical" (default: "" / all)
}

// Suspect represents a config diff correlated with a flaky failure cluster.
type Suspect struct {
	DiffID          string   `json:"diff_id,omitempty"`
	Path            string   `json:"path"`
	File            string   `json:"file,omitempty"`
	Risk            string   `json:"risk"`
	ChangeType      string   `json:"change_type,omitempty"`
	Before          string   `json:"before,omitempty"`
	After           string   `json:"after,omitempty"`
	Reason          string   `json:"reason,omitempty"`
	Score           float64  `json:"score"`
	MatchedKeywords []string `json:"matched_keywords"`
	Explanation     string   `json:"explanation"`
}

// ClusterBlame groups correlated config diff suspects for a single failure cluster.
type ClusterBlame struct {
	ClusterID     string            `json:"cluster_id"`
	Category      classify.Category `json:"category"`
	FailureCount  int               `json:"failure_count"`
	SampleMessage string            `json:"sample_message"`
	Suspects      []Suspect         `json:"suspects"`
}

// Report aggregates DriftSieve blame correlations across all failure clusters.
type Report struct {
	DriftSource     string         `json:"drift_source,omitempty"`
	DriftTarget     string         `json:"drift_target,omitempty"`
	TotalDiffs      int            `json:"total_diffs"`
	MatchedClusters int            `json:"matched_clusters"`
	Clusters        []ClusterBlame `json:"clusters"`
}

var (
	reToken = regexp.MustCompile(`[a-zA-Z][a-zA-Z0-9_]{2,}|\b50[234]\b|\b137\b`)

	categoryKeywords = map[classify.Category][]string{
		classify.CategoryTimingAsync: {
			"timeout", "deadline", "interval", "retry", "backoff", "concurrency",
			"worker", "workers", "async", "delay", "ttl", "heartbeat", "read_timeout",
			"write_timeout", "request_timeout", "idle_timeout", "wait",
		},
		classify.CategorySharedState: {
			"pool", "max_open", "max_conns", "max_connections", "lock", "deadlock",
			"isolation", "db", "database", "postgres", "mysql", "sqlite", "redis",
			"cache", "port", "fixture", "seed", "schema", "transaction", "unique",
		},
		classify.CategoryInfraNetwork: {
			"tls", "ssl", "cert", "certificate", "dns", "endpoint", "upstream",
			"proxy", "gateway", "ingress", "host", "mtls", "keepalive", "dial",
			"network", "cidr", "handshake", "cipher", "502", "503", "504",
		},
		classify.CategoryResourceLimits: {
			"memory", "mem", "limits", "limit", "cpu", "oom", "heap", "quota",
			"storage", "disk", "ephemeral", "ulimit", "max_procs", "gomaxprocs",
			"resources", "cgroup", "137",
		},
		classify.CategoryTestOrder: {
			"parallel", "shuffle", "seed", "isolation", "state", "cleanup", "order",
		},
	}

	stopWords = map[string]bool{
		"the": true, "and": true, "for": true, "from": true, "with": true,
		"that": true, "this": true, "after": true, "before": true, "test": true,
		"tests": true, "fail": true, "failed": true, "failure": true, "error": true,
		"msg": true, "type": true, "trace": true, "line": true, "file": true,
		"expected": true, "actual": true, "got": true, "want": true, "duration": true,
		"timestamp": true, "uuid": true, "hex": true, "addr": true, "pid": true,
		"tmp_path": true, "goroutine": true, "true": true, "false": true, "nil": true,
		"null": true, "none": true, "not": true, "was": true, "were": true,
		"running": true, "internal": true, "pkg": true, "src": true, "github": true,
		"com": true, "org": true, "info": true, "warn": true, "warning": true,
		"exceeded": true, "load": true, "loading": true, "exit": true, "status": true,
		"signal": true, "while": true, "waiting": true, "returned": true, "detected": true,
	}
)

// LoadDriftReport reads and parses a DriftSieve JSON report from disk.
func LoadDriftReport(path string) (*DriftReport, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open drift report %s: %w", path, err)
	}
	defer f.Close()
	return ParseDriftReport(f)
}

// ParseDriftReport parses a DriftSieve JSON report from an io.Reader.
// It accepts standard `diffs` as well as `changes` or `findings` top-level arrays.
func ParseDriftReport(r io.Reader) (*DriftReport, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("read drift report: %w", err)
	}

	var raw struct {
		Tool        string          `json:"tool"`
		Version     string          `json:"version"`
		Source      string          `json:"source"`
		Target      string          `json:"target"`
		GeneratedAt string          `json:"generated_at"`
		Diffs       json.RawMessage `json:"diffs"`
		Changes     json.RawMessage `json:"changes"`
		Findings    json.RawMessage `json:"findings"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("parse drift report json: %w", err)
	}

	arrRaw := raw.Diffs
	if len(arrRaw) == 0 {
		arrRaw = raw.Changes
	}
	if len(arrRaw) == 0 {
		arrRaw = raw.Findings
	}

	var diffs []ConfigDiff
	if len(arrRaw) > 0 {
		var rawItems []struct {
			ID         string `json:"id"`
			Path       string `json:"path"`
			Key        string `json:"key"`
			File       string `json:"file"`
			Category   string `json:"category"`
			Risk       string `json:"risk"`
			Severity   string `json:"severity"`
			RiskScore  int    `json:"risk_score"`
			ChangeType string `json:"change_type"`
			Before     any    `json:"before"`
			OldValue   any    `json:"old_value"`
			After      any    `json:"after"`
			NewValue   any    `json:"new_value"`
			Reason     string `json:"reason"`
		}
		if err := json.Unmarshal(arrRaw, &rawItems); err != nil {
			return nil, fmt.Errorf("parse drift diffs array: %w", err)
		}
		diffs = make([]ConfigDiff, 0, len(rawItems))
		for i, item := range rawItems {
			path := item.Path
			if path == "" {
				path = item.Key
			}
			risk := item.Risk
			if risk == "" {
				risk = item.Severity
			}
			if risk == "" {
				risk = "medium"
			}
			id := item.ID
			if id == "" {
				id = fmt.Sprintf("diff-%03d", i+1)
			}
			before := item.Before
			if before == nil {
				before = item.OldValue
			}
			after := item.After
			if after == nil {
				after = item.NewValue
			}
			diffs = append(diffs, ConfigDiff{
				ID:         id,
				Path:       path,
				File:       item.File,
				Category:   item.Category,
				Risk:       strings.ToLower(risk),
				RiskScore:  item.RiskScore,
				ChangeType: item.ChangeType,
				Before:     stringifyVal(before),
				After:      stringifyVal(after),
				Reason:     item.Reason,
			})
		}
	}

	return &DriftReport{
		Tool:        raw.Tool,
		Version:     raw.Version,
		Source:      raw.Source,
		Target:      raw.Target,
		GeneratedAt: raw.GeneratedAt,
		Diffs:       diffs,
	}, nil
}

// Correlate matches failure clusters against DriftSieve config diffs using category keywords
// and direct failure signature tokens.
func Correlate(clusters []cluster.Cluster, classifications map[string]classify.Classification, drift *DriftReport, opts Options) Report {
	rep := Report{}
	if drift == nil {
		return rep
	}

	rep.DriftSource = drift.Source
	rep.DriftTarget = drift.Target
	rep.TotalDiffs = len(drift.Diffs)

	minRank := riskRank(opts.MinRisk)

	for _, c := range clusters {
		cls := classifications[c.ID]
		directTokens := extractSalientTokens(c, cls)
		catTokens := categoryKeywords[cls.Category]

		var suspects []Suspect
		for _, diff := range drift.Diffs {
			if riskRank(diff.Risk) < minRank {
				continue
			}

			pathCorpus := strings.ToLower(strings.Join([]string{diff.Path, diff.File, diff.Category}, " "))
			pathTokens := tokenizeSet(pathCorpus)
			diffCorpus := strings.ToLower(strings.Join([]string{
				diff.Path, diff.File, diff.Category, diff.Reason, diff.Before, diff.After,
			}, " "))
			diffTokenSet := tokenizeSet(diffCorpus)

			matchedSet := make(map[string]bool)
			var matched []string
			rawScore := 0.0

			for tok := range directTokens {
				if tokenMatchesDiff(tok, pathCorpus, pathTokens) {
					if !matchedSet[tok] {
						matchedSet[tok] = true
						matched = append(matched, tok)
						rawScore += 0.55
					}
				} else if tokenMatchesDiff(tok, diffCorpus, diffTokenSet) {
					if !matchedSet[tok] {
						matchedSet[tok] = true
						matched = append(matched, tok)
						rawScore += 0.25
					}
				}
			}

			for _, kw := range catTokens {
				if tokenMatchesDiff(kw, pathCorpus, pathTokens) {
					if !matchedSet[kw] {
						matchedSet[kw] = true
						matched = append(matched, kw)
						rawScore += 0.45
					}
				} else if tokenMatchesDiff(kw, diffCorpus, diffTokenSet) {
					if !matchedSet[kw] {
						matchedSet[kw] = true
						matched = append(matched, kw)
						rawScore += 0.18
					}
				}
			}

			if len(matched) == 0 {
				continue
			}

			sort.Strings(matched)
			rawScore += riskBonus(diff.Risk, diff.RiskScore)
			score := 1.0 - math.Exp(-rawScore/1.15)
			if score > 0.99 {
				score = 0.99
			}
			score = math.Round(score*100) / 100

			explanation := fmt.Sprintf("matched [%s] against %s risk diff %s",
				strings.Join(matched, ", "), diff.Risk, diff.Path)
			if diff.Before != "" || diff.After != "" {
				explanation += fmt.Sprintf(" (%s -> %s)", diff.Before, diff.After)
			}

			suspects = append(suspects, Suspect{
				DiffID:          diff.ID,
				Path:            diff.Path,
				File:            diff.File,
				Risk:            diff.Risk,
				ChangeType:      diff.ChangeType,
				Before:          diff.Before,
				After:           diff.After,
				Reason:          diff.Reason,
				Score:           score,
				MatchedKeywords: matched,
				Explanation:     explanation,
			})
		}

		sort.Slice(suspects, func(i, j int) bool {
			if suspects[i].Score != suspects[j].Score {
				return suspects[i].Score > suspects[j].Score
			}
			ri, rj := riskRank(suspects[i].Risk), riskRank(suspects[j].Risk)
			if ri != rj {
				return ri > rj
			}
			return suspects[i].Path < suspects[j].Path
		})

		if len(suspects) > 0 {
			rep.MatchedClusters++
		}

		rep.Clusters = append(rep.Clusters, ClusterBlame{
			ClusterID:     c.ID,
			Category:      cls.Category,
			FailureCount:  c.Count,
			SampleMessage: c.SampleMessage,
			Suspects:      suspects,
		})
	}

	return rep
}

func extractSalientTokens(c cluster.Cluster, cls classify.Classification) map[string]bool {
	text := strings.ToLower(strings.Join([]string{
		c.Signature,
		c.SampleMessage,
		strings.Join(cls.Evidence, " "),
	}, " "))

	tokens := make(map[string]bool)
	for _, m := range reToken.FindAllString(text, -1) {
		for _, sub := range splitIdentifier(m) {
			if len(sub) < 3 || stopWords[sub] {
				continue
			}
			tokens[sub] = true
		}
		if len(m) >= 3 && !stopWords[m] {
			tokens[m] = true
		}
	}
	return tokens
}

func tokenizeSet(text string) map[string]bool {
	set := make(map[string]bool)
	for _, m := range reToken.FindAllString(text, -1) {
		set[m] = true
		for _, sub := range splitIdentifier(m) {
			if len(sub) >= 2 {
				set[sub] = true
			}
		}
	}
	return set
}

func splitIdentifier(tok string) []string {
	return strings.FieldsFunc(tok, func(r rune) bool {
		return r == '_' || r == '-' || r == '.' || r == '/'
	})
}

func tokenMatchesDiff(kw, diffCorpus string, diffTokens map[string]bool) bool {
	if diffTokens[kw] {
		return true
	}
	if strings.Contains(kw, "_") && strings.Contains(diffCorpus, kw) {
		return true
	}
	// Prefix stem match for closely related config names (e.g. "timeout" vs "timeouts", "limit" vs "limits").
	if len(kw) >= 4 {
		for dt := range diffTokens {
			if strings.HasPrefix(dt, kw) || strings.HasPrefix(kw, dt) && len(dt) >= 4 {
				return true
			}
		}
	}
	return false
}

func riskRank(risk string) int {
	switch strings.ToLower(strings.TrimSpace(risk)) {
	case "critical":
		return 4
	case "high":
		return 3
	case "medium", "med":
		return 2
	case "low":
		return 1
	default:
		return 0
	}
}

func riskBonus(risk string, score int) float64 {
	switch strings.ToLower(strings.TrimSpace(risk)) {
	case "critical":
		return 0.25
	case "high":
		return 0.20
	case "medium", "med":
		return 0.10
	case "low":
		return 0.02
	default:
		if score >= 80 {
			return 0.20
		}
		if score >= 50 {
			return 0.10
		}
		return 0.0
	}
}

func stringifyVal(v any) string {
	if v == nil {
		return ""
	}
	switch t := v.(type) {
	case string:
		return t
	default:
		b, err := json.Marshal(t)
		if err != nil {
			return fmt.Sprint(t)
		}
		return string(b)
	}
}
