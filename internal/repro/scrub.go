package repro

import (
	"regexp"
	"strings"

	"github.com/devsy-org/devsy/pkg/secretmask"
)

const mask = "***"

var tokenPatterns = []*regexp.Regexp{
	regexp.MustCompile(`gh[pousr]_[A-Za-z0-9]{20,}`),
	regexp.MustCompile(`github_pat_[A-Za-z0-9_]{20,}`),
	regexp.MustCompile(`glpat-[A-Za-z0-9_-]{20,}`),
	regexp.MustCompile(`sk-[A-Za-z0-9_-]{20,}`),
	regexp.MustCompile(`(?:AKIA|ASIA)[A-Z0-9]{16}`),
	regexp.MustCompile(`xox[abprs]-[A-Za-z0-9-]{10,}`),
	regexp.MustCompile(`eyJ[A-Za-z0-9_-]{8,}\.eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}`),
	regexp.MustCompile(
		`(?s)-----BEGIN [A-Z ]*PRIVATE KEY-----.*?(?:-----END [A-Z ]*PRIVATE KEY-----|$)`,
	),
}

func Scrub(text string) string {
	return scrubWith(secretmask.NewRedactor(nil), text)
}

func scrubWith(redactor *secretmask.Redactor, text string) string {
	text = redactor.Redact(text)
	for _, pattern := range tokenPatterns {
		text = pattern.ReplaceAllString(text, mask)
	}
	return strings.ToValidUTF8(text, "\uFFFD")
}
