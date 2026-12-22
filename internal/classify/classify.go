package classify

import (
	"fmt"
	"math"
	"regexp"
	"sort"
	"strings"

	"github.com/chandanasrividya99/flakesieve/internal/cluster"
	"github.com/chandanasrividya99/flakesieve/internal/ingest"
)

// Category represents a root-cause classification for a flaky failure cluster.
type Category string

const (
	CategoryTimingAsync    Category = "timing_async"
	CategoryTestOrder      Category = "test_order"
	CategorySharedState    Category = "shared_state"
	CategoryInfraNetwork   Category = "infra_network"
	CategoryResourceLimits Category = "resource_limits"
	CategoryUnknown        Category = "unknown"
)

// Classification holds the root-cause label, confidence score, and exact grounded evidence.
type Classification struct {
	Category   Category `json:"category"`
	Confidence float64  `json:"confidence"`
	Evidence   []string `json:"evidence"`
	Rationale  string   `json:"rationale"`
}

type rule struct {
	category Category
	weight   float64
	pattern  *regexp.Regexp
}

var rules = []rule{
	// resource_limits
	{CategoryResourceLimits, 4.0, regexp.MustCompile(`(?i)\b(?:OOMKilled|out of memory|cannot allocate memory)\b`)},
	{CategoryResourceLimits, 4.0, regexp.MustCompile(`(?i)\bexit (?:code|status)\s+137\b`)},
	{CategoryResourceLimits, 3.5, regexp.MustCompile(`(?i)\b(?:signal:\s*killed|SIGKILL|oom-killer)\b`)},
	{CategoryResourceLimits, 3.8, regexp.MustCompile(`(?i)\b(?:no space left on device|ENOSPC)\b`)},
	{CategoryResourceLimits, 3.2, regexp.MustCompile(`(?i)\b(?:too many open files|EMFILE|memory limit exceeded|cgroup memory|exceeded memory limit)\b`)},
	{CategoryResourceLimits, 2.2, regexp.MustCompile(`(?i)\b(?:oom|killed)\b`)},

	// infra_network (specific phrases weighted above generic timeout)
	{CategoryInfraNetwork, 4.2, regexp.MustCompile(`(?i)\bTLS handshake(?: timeout| failure| error)?\b`)},
	{CategoryInfraNetwork, 3.8, regexp.MustCompile(`(?i)\b(?:x509:\s*[^\n;]+|certificate (?:signed by unknown authority|has expired|verify failed))\b`)},
	{CategoryInfraNetwork, 3.8, regexp.MustCompile(`(?i)\b(?:no such host|NXDOMAIN|DNS (?:lookup|resolution) failed|lookup [^\s:]+: (?:no such host|server misbehaving))\b`)},
	{CategoryInfraNetwork, 3.8, regexp.MustCompile(`(?i)\b(?:connection refused|ECONNREFUSED|connection reset by peer|ECONNRESET|network is unreachable)\b`)},
	{CategoryInfraNetwork, 3.6, regexp.MustCompile(`(?i)\b(?:502 Bad Gateway|503 Service Unavailable|504 Gateway Timeout|(?:HTTP|status(?: code)?)\s*50[234])\b`)},
	{CategoryInfraNetwork, 2.5, regexp.MustCompile(`(?i)\b(?:dial tcp|upstream connect error|bad gateway|service unavailable)\b`)},

	// shared_state (DB locks, duplicate keys, dirty fixtures, port conflicts)
	{CategorySharedState, 4.0, regexp.MustCompile(`(?i)\b(?:deadlock detected|SQLSTATE 40P01|database is locked|lock wait timeout exceeded|could not obtain lock)\b`)},
	{CategorySharedState, 4.0, regexp.MustCompile(`(?i)\b(?:duplicate key(?: value violates unique constraint)?|unique constraint(?: failed| violation)?|UNIQUE constraint failed)\b`)},
	{CategorySharedState, 4.0, regexp.MustCompile(`(?i)\b(?:address already in use|port(?: \d+)? (?:is )?already in use|EADDRINUSE|bind: address already in use)\b`)},
	{CategorySharedState, 3.5, regexp.MustCompile(`(?i)\b(?:dirty fixture|shared fixture|fixture already exists|table [^\s]+ already exists|concurrent map (?:writes|read and map write))\b`)},
	{CategorySharedState, 3.0, regexp.MustCompile(`(?i)\b(?:connection pool exhausted|too many clients already|resource temporarily unavailable|lock contention)\b`)},

	// timing_async (timeouts, races, context deadline, async eventual assertions)
	{CategoryTimingAsync, 4.0, regexp.MustCompile(`(?i)\b(?:WARNING:\s*DATA RACE|DATA RACE|race detected|race condition)\b`)},
	{CategoryTimingAsync, 3.8, regexp.MustCompile(`(?i)\bcontext deadline exceeded\b`)},
	{CategoryTimingAsync, 3.2, regexp.MustCompile(`(?i)\b(?:i/o timeout|test timed out|deadline exceeded|condition never satisfied|eventually failed)\b`)},
	{CategoryTimingAsync, 2.5, regexp.MustCompile(`(?i)\b(?:timed out|timeout waiting|async timeout|channel closed|send on closed channel)\b`)},

	// test_order (explicit text evidence; structural order correlation handled below)
	{CategoryTestOrder, 3.8, regexp.MustCompile(`(?i)\b(?:order[- ]dependent|test order|state pollution|leftover state|dirty state from|residual state)\b`)},
	{CategoryTestOrder, 2.6, regexp.MustCompile(`(?i)\b(?:expected empty (?:table|cache|store|registry)|unexpected leftover|polluted global)\b`)},
}

// Classify analyzes a single failure cluster (and optional historical dataset for test-order detection)
// and returns a grounded root-cause Classification.
func Classify(c cluster.Cluster, ds *ingest.Dataset) Classification {
	corpus := buildCorpus(c)

	scores := make(map[Category]float64)
	evidence := make(map[Category][]string)
	seenEvidence := make(map[Category]map[string]bool)

	addEvidence := func(cat Category, weight float64, token string) {
		token = strings.TrimSpace(token)
		if token == "" {
			return
		}
		if seenEvidence[cat] == nil {
			seenEvidence[cat] = make(map[string]bool)
		}
		key := strings.ToLower(token)
		if seenEvidence[cat][key] {
			return
		}
		// Avoid emitting a shorter token already subsumed by an existing evidence token
		// (e.g., "killed" after "signal: killed" or "deadline exceeded" after "context deadline exceeded").
		for existing := range seenEvidence[cat] {
			if strings.Contains(existing, key) {
				return
			}
		}
		seenEvidence[cat][key] = true
		evidence[cat] = append(evidence[cat], token)
		scores[cat] += weight
	}

	for _, r := range rules {
		matches := r.pattern.FindAllString(corpus, 3)
		for _, m := range matches {
			addEvidence(r.category, r.weight, m)
		}
	}

	// Structural cross-run predecessor analysis for test_order detection.
	for _, ev := range detectOrderDependency(c, ds) {
		addEvidence(CategoryTestOrder, 4.5, ev)
	}

	if len(scores) == 0 {
		return Classification{
			Category:   CategoryUnknown,
			Confidence: 0.0,
			Evidence:   nil,
			Rationale:  "no known root-cause signature tokens matched",
		}
	}

	type scored struct {
		cat   Category
		score float64
	}
	ranked := make([]scored, 0, len(scores))
	for cat, sc := range scores {
		ranked = append(ranked, scored{cat: cat, score: sc})
	}
	sort.Slice(ranked, func(i, j int) bool {
		if ranked[i].score != ranked[j].score {
			return ranked[i].score > ranked[j].score
		}
		return ranked[i].cat < ranked[j].cat
	})

	winner := ranked[0]
	runnerUpScore := 0.0
	if len(ranked) > 1 {
		runnerUpScore = ranked[1].score
	}

	conf := computeConfidence(winner.score, runnerUpScore)
	ev := evidence[winner.cat]

	return Classification{
		Category:   winner.cat,
		Confidence: conf,
		Evidence:   ev,
		Rationale:  fmt.Sprintf("matched %d %s indicator(s): %s", len(ev), winner.cat, strings.Join(ev, ", ")),
	}
}

// ClassifyAll classifies every cluster in a clustering result, returning a map keyed by Cluster.ID.
func ClassifyAll(res cluster.Result, ds *ingest.Dataset) map[string]Classification {
	out := make(map[string]Classification, len(res.Clusters))
	for _, c := range res.Clusters {
		out[c.ID] = Classify(c, ds)
	}
	return out
}

func buildCorpus(c cluster.Cluster) string {
	var b strings.Builder
	if c.SampleMessage != "" {
		b.WriteString(c.SampleMessage)
		b.WriteByte('\n')
	}
	if c.SampleStackTrace != "" {
		b.WriteString(c.SampleStackTrace)
		b.WriteByte('\n')
	}
	// Also inspect up to 5 occurrences so unique failure types or messages aren't missed.
	limit := len(c.Occurrences)
	if limit > 5 {
		limit = 5
	}
	for i := 0; i < limit; i++ {
		occ := c.Occurrences[i]
		if occ.FailureType != "" {
			b.WriteString(occ.FailureType)
			b.WriteByte('\n')
		}
		if occ.Message != "" && occ.Message != c.SampleMessage {
			b.WriteString(occ.Message)
			b.WriteByte('\n')
		}
	}
	return b.String()
}

// detectOrderDependency checks cross-run history to detect tests that fail consistently
// when immediately preceded by a specific test and pass when preceded differently.
func detectOrderDependency(c cluster.Cluster, ds *ingest.Dataset) []string {
	if ds == nil || len(ds.Histories) == 0 {
		return nil
	}

	var signals []string
	for _, testName := range c.AffectedTests {
		h, ok := ds.Histories[testName]
		if !ok || h.Failures < 2 || h.Passes == 0 {
			continue
		}

		failByPrev := make(map[string]int)
		passByPrev := make(map[string]int)
		for _, rs := range h.RunStatuses {
			if rs.Status.IsFailure() && rs.PrevTest != "" {
				failByPrev[rs.PrevTest]++
			} else if rs.Status == ingest.StatusPass {
				passByPrev[rs.PrevTest]++
			}
		}

		var topPrev string
		topCount := 0
		for prev, cnt := range failByPrev {
			if cnt > topCount || (cnt == topCount && prev < topPrev) {
				topPrev = prev
				topCount = cnt
			}
		}

		if topPrev == "" || topCount < 2 {
			continue
		}

		// Require strong correlation: >=80% of failures preceded by topPrev,
		// and passes occurred when NOT preceded by topPrev (and never or rarely passed after topPrev).
		passAfterTop := passByPrev[topPrev]
		passOtherwise := h.Passes - passAfterTop
		failRatio := float64(topCount) / float64(h.Failures)
		if failRatio >= 0.80 && passOtherwise > 0 && passAfterTop == 0 {
			signals = append(signals, fmt.Sprintf(
				"order_dependency: %s failed %d/%d times after %s (passed %d times otherwise)",
				testName, topCount, h.Failures, topPrev, passOtherwise,
			))
		}
	}

	sort.Strings(signals)
	return signals
}

func computeConfidence(winnerScore, runnerUpScore float64) float64 {
	if winnerScore <= 0 {
		return 0.0
	}
	base := 1.0 - math.Exp(-winnerScore/2.4)
	if runnerUpScore > 0 {
		margin := (winnerScore - runnerUpScore) / winnerScore
		base = base * (0.72 + 0.28*margin)
	}
	if base < 0.40 {
		base = 0.40
	}
	if base > 0.99 {
		base = 0.99
	}
	return math.Round(base*100) / 100
}
