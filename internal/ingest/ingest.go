package ingest

import (
	"bytes"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// Load ingests one or more files or directories of JUnit XML and plain CI log artifacts.
func Load(paths ...string) (*Dataset, error) {
	if len(paths) == 0 {
		return nil, fmt.Errorf("no input paths provided")
	}

	var files []string
	seen := make(map[string]bool)

	for _, p := range paths {
		info, err := os.Stat(p)
		if err != nil {
			return nil, fmt.Errorf("stat input %s: %w", p, err)
		}
		if !info.IsDir() {
			if !seen[p] {
				seen[p] = true
				files = append(files, p)
			}
			continue
		}

		err = filepath.WalkDir(p, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() {
				return nil
			}
			if isSupportedArtifact(path) && !seen[path] {
				seen[path] = true
				files = append(files, path)
			}
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("walk directory %s: %w", p, err)
		}
	}

	if len(files) == 0 {
		return nil, fmt.Errorf("no supported JUnit XML or CI log files found")
	}

	sort.Slice(files, func(i, j int) bool {
		return naturalLess(files[i], files[j])
	})

	runs := make([]Run, 0, len(files))
	for _, f := range files {
		run, err := ParseFile(f)
		if err != nil {
			return nil, err
		}
		runs = append(runs, run)
	}

	return BuildDataset(runs), nil
}

// ParseFile reads a single JUnit XML or plain CI log file.
func ParseFile(path string) (Run, error) {
	f, err := os.Open(path)
	if err != nil {
		return Run{}, fmt.Errorf("open %s: %w", path, err)
	}
	defer f.Close()

	return ParseReader(f, path)
}

// ParseReader parses a JUnit XML or plain CI log stream, auto-detecting the format.
func ParseReader(r io.Reader, sourceFile string) (Run, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return Run{}, fmt.Errorf("read %s: %w", sourceFile, err)
	}

	runID := deriveRunID(sourceFile)
	if looksLikeXML(sourceFile, data) {
		return ParseJUnit(bytes.NewReader(data), runID, sourceFile)
	}
	return ParseCILog(bytes.NewReader(data), runID, sourceFile)
}

// BuildDataset computes cross-run test histories, pass/fail flips, and summary counts.
func BuildDataset(runs []Run) *Dataset {
	ds := &Dataset{
		Runs:      runs,
		Histories: make(map[string]*TestHistory),
	}

	for _, run := range runs {
		ds.TotalTestCases += run.TotalTests
		ds.TotalFailures += run.Failed + run.Errors

		for _, tc := range run.TestCases {
			h, ok := ds.Histories[tc.FullName]
			if !ok {
				h = &TestHistory{FullName: tc.FullName}
				ds.Histories[tc.FullName] = h
			}
			h.TotalRuns++
			switch {
			case tc.Status == StatusPass:
				h.Passes++
			case tc.Status.IsFailure():
				h.Failures++
			case tc.Status == StatusSkip:
				h.Skips++
			}
			h.RunStatuses = append(h.RunStatuses, RunStatus{
				RunID:    run.ID,
				Status:   tc.Status,
				PrevTest: tc.PrevTest,
				Duration: tc.Duration,
			})
		}
	}

	for _, h := range ds.Histories {
		executed := h.Passes + h.Failures
		if executed > 0 {
			h.FailureRate = float64(h.Failures) / float64(executed)
		}
		h.IsFlaky = h.Passes > 0 && h.Failures > 0
		h.Flips = countFlips(h.RunStatuses)
		if h.IsFlaky {
			ds.FlakyTests++
		}
	}

	return ds
}

func countFlips(statuses []RunStatus) int {
	flips := 0
	var lastOutcome *bool // true = pass, false = fail
	for _, rs := range statuses {
		if rs.Status == StatusSkip {
			continue
		}
		passed := rs.Status == StatusPass
		if lastOutcome != nil && *lastOutcome != passed {
			flips++
		}
		val := passed
		lastOutcome = &val
	}
	return flips
}

func isSupportedArtifact(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".xml", ".junit", ".log", ".txt":
		return true
	default:
		return false
	}
}

func looksLikeXML(sourceFile string, data []byte) bool {
	ext := strings.ToLower(filepath.Ext(sourceFile))
	if ext == ".xml" || ext == ".junit" {
		return true
	}
	trimmed := bytes.TrimSpace(data)
	return bytes.HasPrefix(trimmed, []byte("<?xml")) ||
		bytes.HasPrefix(trimmed, []byte("<testsuites")) ||
		bytes.HasPrefix(trimmed, []byte("<testsuite"))
}

func deriveRunID(sourceFile string) string {
	base := filepath.Base(sourceFile)
	ext := filepath.Ext(base)
	id := strings.TrimSuffix(base, ext)
	if id == "" {
		return "run"
	}
	return id
}

// naturalLess compares strings with embedded numbers numerically (e.g., run-2 < run-10).
func naturalLess(a, b string) bool {
	ia, ib := 0, 0
	for ia < len(a) && ib < len(b) {
		ra, rb := rune(a[ia]), rune(b[ib])
		if unicode.IsDigit(ra) && unicode.IsDigit(rb) {
			ja := ia
			for ja < len(a) && unicode.IsDigit(rune(a[ja])) {
				ja++
			}
			jb := ib
			for jb < len(b) && unicode.IsDigit(rune(b[jb])) {
				jb++
			}
			na, errA := strconv.Atoi(a[ia:ja])
			nb, errB := strconv.Atoi(b[ib:jb])
			if errA == nil && errB == nil && na != nb {
				return na < nb
			}
			if ja-ia != jb-ib {
				return ja-ia < jb-ib
			}
			ia, ib = ja, jb
			continue
		}
		if a[ia] != b[ib] {
			return a[ia] < b[ib]
		}
		ia++
		ib++
	}
	return len(a) < len(b)
}
