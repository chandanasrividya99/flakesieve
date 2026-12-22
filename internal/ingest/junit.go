package ingest

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

type xmlTestSuites struct {
	XMLName xml.Name       `xml:"testsuites"`
	Name    string         `xml:"name,attr"`
	Time    string         `xml:"time,attr"`
	Suites  []xmlTestSuite `xml:"testsuite"`
}

type xmlTestSuite struct {
	XMLName   xml.Name       `xml:"testsuite"`
	Name      string         `xml:"name,attr"`
	Time      string         `xml:"time,attr"`
	TestCases []xmlTestCase  `xml:"testcase"`
	Suites    []xmlTestSuite `xml:"testsuite"`
}

type xmlTestCase struct {
	ClassName string           `xml:"classname,attr"`
	Name      string           `xml:"name,attr"`
	Time      string           `xml:"time,attr"`
	Failures  []xmlFailureNode `xml:"failure"`
	Errors    []xmlFailureNode `xml:"error"`
	Skipped   []xmlSkippedNode `xml:"skipped"`
	SystemErr string           `xml:"system-err"`
}

type xmlFailureNode struct {
	Message string `xml:"message,attr"`
	Type    string `xml:"type,attr"`
	Body    string `xml:",chardata"`
}

type xmlSkippedNode struct {
	Message string `xml:"message,attr"`
}

// ParseJUnit parses a JUnit XML stream containing either <testsuites> or <testsuite>.
func ParseJUnit(r io.Reader, runID, sourceFile string) (Run, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return Run{}, fmt.Errorf("read junit xml %s: %w", sourceFile, err)
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return Run{}, fmt.Errorf("empty junit xml %s", sourceFile)
	}

	rootName, err := detectXMLRoot(trimmed)
	if err != nil {
		return Run{}, fmt.Errorf("parse junit xml %s: %w", sourceFile, err)
	}

	var suites []xmlTestSuite
	var rootDuration time.Duration

	switch rootName {
	case "testsuites":
		var ts xmlTestSuites
		if err := xml.Unmarshal(trimmed, &ts); err != nil {
			return Run{}, fmt.Errorf("unmarshal testsuites %s: %w", sourceFile, err)
		}
		suites = ts.Suites
		rootDuration = parseSecondsDuration(ts.Time)
	case "testsuite":
		var suite xmlTestSuite
		if err := xml.Unmarshal(trimmed, &suite); err != nil {
			return Run{}, fmt.Errorf("unmarshal testsuite %s: %w", sourceFile, err)
		}
		suites = []xmlTestSuite{suite}
	default:
		return Run{}, fmt.Errorf("unsupported junit root element <%s> in %s", rootName, sourceFile)
	}

	run := Run{
		ID:         runID,
		SourceFile: sourceFile,
		Format:     "junit",
	}

	var suiteDurationSum time.Duration
	var caseDurationSum time.Duration

	var walkSuite func(s xmlTestSuite)
	walkSuite = func(s xmlTestSuite) {
		if d := parseSecondsDuration(s.Time); d > 0 && len(s.Suites) == 0 {
			suiteDurationSum += d
		} else if d > 0 && len(s.TestCases) > 0 {
			suiteDurationSum += d
		}

		prevTest := ""
		for idx, tc := range s.TestCases {
			dur := parseSecondsDuration(tc.Time)
			caseDurationSum += dur

			fullName := MakeFullName(strings.TrimSpace(tc.ClassName), strings.TrimSpace(tc.Name))
			item := TestCase{
				RunID:      runID,
				SourceFile: sourceFile,
				Suite:      strings.TrimSpace(s.Name),
				ClassName:  strings.TrimSpace(tc.ClassName),
				Name:       strings.TrimSpace(tc.Name),
				FullName:   fullName,
				Status:     StatusPass,
				Duration:   dur,
				OrderIndex: idx,
				PrevTest:   prevTest,
			}

			switch {
			case len(tc.Failures) > 0:
				item.Status = StatusFail
				item.FailureType, item.Message, item.StackTrace = combineFailureNodes(tc.Failures, tc.SystemErr)
				run.Failed++
			case len(tc.Errors) > 0:
				item.Status = StatusError
				item.FailureType, item.Message, item.StackTrace = combineFailureNodes(tc.Errors, tc.SystemErr)
				run.Errors++
			case len(tc.Skipped) > 0:
				item.Status = StatusSkip
				run.Skipped++
			default:
				run.Passed++
			}

			run.TestCases = append(run.TestCases, item)
			run.TotalTests++
			if item.Status != StatusSkip {
				prevTest = fullName
			}
		}

		for _, child := range s.Suites {
			walkSuite(child)
		}
	}

	for _, s := range suites {
		walkSuite(s)
	}

	switch {
	case rootDuration > 0:
		run.Duration = rootDuration
	case suiteDurationSum > 0:
		run.Duration = suiteDurationSum
	default:
		run.Duration = caseDurationSum
	}

	return run, nil
}

func detectXMLRoot(data []byte) (string, error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	for {
		tok, err := dec.Token()
		if err != nil {
			return "", err
		}
		if start, ok := tok.(xml.StartElement); ok {
			return start.Name.Local, nil
		}
	}
}

func combineFailureNodes(nodes []xmlFailureNode, sysErr string) (failureType, message, stack string) {
	var messages []string
	var bodies []string
	for _, n := range nodes {
		if failureType == "" && strings.TrimSpace(n.Type) != "" {
			failureType = strings.TrimSpace(n.Type)
		}
		if m := strings.TrimSpace(n.Message); m != "" {
			messages = append(messages, m)
		}
		if b := strings.TrimSpace(n.Body); b != "" {
			bodies = append(bodies, b)
		}
	}
	if s := strings.TrimSpace(sysErr); s != "" && len(bodies) == 0 {
		bodies = append(bodies, s)
	}
	message = strings.Join(messages, "; ")
	stack = strings.Join(bodies, "\n")
	if message == "" && stack != "" {
		firstLine, _, _ := strings.Cut(stack, "\n")
		message = strings.TrimSpace(firstLine)
	}
	return failureType, message, stack
}

func parseSecondsDuration(raw string) time.Duration {
	raw = strings.TrimSpace(strings.ReplaceAll(raw, ",", ""))
	if raw == "" {
		return 0
	}
	secs, err := strconv.ParseFloat(raw, 64)
	if err != nil || secs < 0 {
		return 0
	}
	return time.Duration(secs * float64(time.Second))
}
