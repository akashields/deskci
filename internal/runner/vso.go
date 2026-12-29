package runner

import (
	"regexp"
	"strings"

	"github.com/akashields/deskci/internal/store"
)

var (
	vsoCmdRe      = regexp.MustCompile(`^##vso\[([a-zA-Z0-9_.]+)(?:\s+([^\]]*))?\](.*)$`)
	msbuildErrRe  = regexp.MustCompile(`(?i)\b(error|warning)\s+([A-Z]{2,6}\d{3,5})\s*:\s*(.+)$`)
)

type VSOCommand struct {
	Kind       string // setvariable | logissue | updatebuildnumber
	Properties map[string]string
	Value      string
}

// ParseVSO inspects a log line for Azure DevOps ##vso[...] directives.
func ParseVSO(line string) (*VSOCommand, bool) {
	trimmed := strings.TrimSpace(line)
	m := vsoCmdRe.FindStringSubmatch(trimmed)
	if m == nil {
		return nil, false
	}
	props := make(map[string]string)
	if rawProps := strings.TrimSpace(m[2]); rawProps != "" {
		for _, pair := range strings.Split(rawProps, ";") {
			pair = strings.TrimSpace(pair)
			if pair == "" {
				continue
			}
			kv := strings.SplitN(pair, "=", 2)
			if len(kv) == 2 {
				props[strings.ToLower(strings.TrimSpace(kv[0]))] = strings.TrimSpace(kv[1])
			}
		}
	}
	return &VSOCommand{
		Kind:       strings.ToLower(m[1]),
		Properties: props,
		Value:      strings.TrimSpace(m[3]),
	}, true
}

// DetectCompilerIssue detects common MSBuild / Roslyn / C# / VB error and warning lines.
func DetectCompilerIssue(line, stepName string) (*store.Issue, bool) {
	clean := stripANSI(line)
	m := msbuildErrRe.FindStringSubmatch(clean)
	if m == nil {
		return nil, false
	}
	kind := strings.ToLower(m[1])
	code := strings.ToUpper(m[2])
	msg := strings.TrimSpace(m[3])
	return &store.Issue{
		Type:    kind,
		Message: code + ": " + msg,
		Step:    stepName,
		Source:  "compiler",
	}, true
}

var ansiRe = regexp.MustCompile(`\x1b\[[0-9;]*[a-zA-Z]`)

func stripANSI(s string) string {
	return ansiRe.ReplaceAllString(s, "")
}
