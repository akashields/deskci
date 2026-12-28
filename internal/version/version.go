package version

import (
	"fmt"
	"regexp"
	"strings"
	"time"
)

var (
	dateTokenRe = regexp.MustCompile(`\$\(Date:([^)]+)\)`)
	revTokenRe  = regexp.MustCompile(`\$\(Rev:(r+)\)`)
	varTokenRe  = regexp.MustCompile(`\$\(([A-Za-z0-9_.-]+)\)`)
)

// Format renders an Azure DevOps-style build number template such as
// "$(Major).$(Minor).$(Date:yyyyMMdd)$(Rev:r)".
// nextRev is invoked with the revision key (the template with variables and dates
// resolved, and the $(Rev:...) token preserved as a placeholder) so the revision
// resets whenever the date or prefix changes.
func Format(tmpl string, vars map[string]string, now time.Time, nextRev func(key string) (int, error)) (string, int, error) {
	if strings.TrimSpace(tmpl) == "" {
		tmpl = "$(Date:yyyyMMdd).$(Rev:r)"
	}

	// 1. Expand $(Date:...) tokens.
	expanded := dateTokenRe.ReplaceAllStringFunc(tmpl, func(match string) string {
		sub := dateTokenRe.FindStringSubmatch(match)
		if len(sub) < 2 {
			return match
		}
		return now.Format(convertDotNetDateFormat(sub[1]))
	})

	// 2. Expand known $(VarName) tokens (case-insensitive lookup), leaving $(Rev:...) intact.
	lowerVars := make(map[string]string, len(vars))
	for k, v := range vars {
		lowerVars[strings.ToLower(k)] = v
	}
	expanded = varTokenRe.ReplaceAllStringFunc(expanded, func(match string) string {
		sub := varTokenRe.FindStringSubmatch(match)
		if len(sub) < 2 {
			return match
		}
		if val, ok := lowerVars[strings.ToLower(sub[1])]; ok {
			return val
		}
		return match
	})

	// 3. Expand $(Rev:r...) token using persistent counter keyed by expanded prefix.
	rev := 1
	if revTokenRe.MatchString(expanded) {
		var err error
		revKey := expanded
		if nextRev != nil {
			rev, err = nextRev(revKey)
			if err != nil {
				return "", 0, fmt.Errorf("allocate build revision: %w", err)
			}
		}
		expanded = revTokenRe.ReplaceAllStringFunc(expanded, func(match string) string {
			sub := revTokenRe.FindStringSubmatch(match)
			width := 1
			if len(sub) >= 2 {
				width = len(sub[1])
			}
			return fmt.Sprintf("%0*d", width, rev)
		})
	}

	return expanded, rev, nil
}

// convertDotNetDateFormat translates common .NET / Azure DevOps date format tokens
// into Go time.Format layouts.
func convertDotNetDateFormat(fmtStr string) string {
	replacer := strings.NewReplacer(
		"yyyy", "2006",
		"yy", "06",
		"MM", "01",
		"dd", "02",
		"HH", "15",
		"mm", "04",
		"ss", "05",
	)
	return replacer.Replace(fmtStr)
}
