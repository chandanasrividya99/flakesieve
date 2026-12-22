package cluster

import (
	"regexp"
	"strings"
)

var (
	// Order matters: more specific patterns run before broader ones.
	reISOTimestamp  = regexp.MustCompile(`\b\d{4}[-/]\d{2}[-/]\d{2}[T\s]\d{2}:\d{2}:\d{2}(?:[.,]\d+)?(?:Z|[+-]\d{2}:?\d{2})?\b`)
	reDateOnly      = regexp.MustCompile(`\b\d{4}-\d{2}-\d{2}\b`)
	reTimeOfDay     = regexp.MustCompile(`\b\d{2}:\d{2}:\d{2}(?:[.,]\d+)?\b`)
	reUUID          = regexp.MustCompile(`(?i)\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`)
	reTmpPathUnix   = regexp.MustCompile(`(?:/private)?(?:/tmp|/var/folders/[^\s:'"]+/T|/var/tmp)/[^\s:'"),\]]+`)
	reTmpPathWin    = regexp.MustCompile(`(?i)[a-z]:\\(?:users\\[^\s\\]+\\appdata\\local\\temp|windows\\temp)\\[^\s:'"),\]]+`)
	reReqID         = regexp.MustCompile(`(?i)\b(?:req|request|trace|span|corr|correlation|session|tx|txn)[-_]?id([=:\s]+)[a-zA-Z0-9_-]{6,}\b`)
	reStackOffset   = regexp.MustCompile(`\+0x[0-9a-fA-F]+`)
	reHexAddr       = regexp.MustCompile(`\b0x[0-9a-fA-F]{4,}\b`)
	reIPv6Port      = regexp.MustCompile(`\[[0-9a-fA-F:]+\]:\d{2,5}\b`)
	reIPv4Port      = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}:\d{2,5}\b`)
	reHostPort      = regexp.MustCompile(`\b(localhost|[a-zA-Z0-9-]+(?:\.[a-zA-Z0-9-]+)*):(\d{2,5})\b`)
	rePortPhrase    = regexp.MustCompile(`(?i)\bport([=:\s]+)\d{2,5}\b`)
	rePID           = regexp.MustCompile(`(?i)\bpid([=:\s]+)\d+\b`)
	reGoroutine     = regexp.MustCompile(`\bgoroutine\s+\d+\b`)
	reDuration      = regexp.MustCompile(`\b\d+(?:\.\d+)?(?:ns|us|µs|μs|ms|s)\b`)
	reCompoundDur   = regexp.MustCompile(`\b\d+m\d+(?:\.\d+)?s\b`)
	reMultiSpace    = regexp.MustCompile(`[ \t]+`)
	sourceFileExts  = map[string]bool{"go": true, "py": true, "js": true, "ts": true, "jsx": true, "tsx": true, "java": true, "rs": true, "rb": true, "c": true, "cc": true, "cpp": true, "h": true, "hpp": true, "cs": true, "php": true, "kt": true, "swift": true}
)

// Normalize replaces volatile runtime tokens (timestamps, UUIDs, hex addresses,
// ephemeral ports, PIDs, goroutine IDs, temp paths, and variable durations)
// with deterministic placeholders.
func Normalize(input string) string {
	s := strings.ReplaceAll(input, "\r\n", "\n")
	s = reISOTimestamp.ReplaceAllString(s, "<TIMESTAMP>")
	s = reDateOnly.ReplaceAllString(s, "<DATE>")
	s = reTimeOfDay.ReplaceAllString(s, "<TIMESTAMP>")
	s = reUUID.ReplaceAllString(s, "<UUID>")
	s = reTmpPathUnix.ReplaceAllString(s, "<TMP_PATH>")
	s = reTmpPathWin.ReplaceAllString(s, "<TMP_PATH>")
	s = reReqID.ReplaceAllString(s, "id${1}<ID>")
	s = reStackOffset.ReplaceAllString(s, "+<HEX>")
	s = reHexAddr.ReplaceAllString(s, "<HEX>")
	s = reIPv6Port.ReplaceAllString(s, "<ADDR>:<PORT>")
	s = reIPv4Port.ReplaceAllString(s, "<ADDR>:<PORT>")
	s = replaceHostPorts(s)
	s = rePortPhrase.ReplaceAllString(s, "port${1}<PORT>")
	s = rePID.ReplaceAllString(s, "pid${1}<PID>")
	s = reGoroutine.ReplaceAllString(s, "goroutine <ID>")
	s = reCompoundDur.ReplaceAllString(s, "<DURATION>")
	s = reDuration.ReplaceAllString(s, "<DURATION>")

	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSpace(reMultiSpace.ReplaceAllString(line, " "))
		if line != "" {
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
}

// replaceHostPorts normalizes host:port pairs while preserving source code file:line references.
func replaceHostPorts(s string) string {
	return reHostPort.ReplaceAllStringFunc(s, func(match string) string {
		host, _, ok := strings.Cut(match, ":")
		if !ok {
			return match
		}
		if dotIdx := strings.LastIndex(host, "."); dotIdx >= 0 {
			ext := strings.ToLower(host[dotIdx+1:])
			if sourceFileExts[ext] {
				return match
			}
		}
		return host + ":<PORT>"
	})
}
