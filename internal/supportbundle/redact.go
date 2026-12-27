package supportbundle

import (
	"strings"

	"github.com/devsy-org/devsy/internal/secretmask"
	"github.com/devsy-org/devsy/logging/redact"
)

const minPasswordBytes = 4

type cleaner struct {
	redactor *redact.Redactor
	home     string
}

func newCleaner(environment, values []string, home string) cleaner {
	return cleaner{
		redactor: redact.New(redact.Options{
			Environment:        environment,
			Values:             values,
			MinExplicitBytes:   minPasswordBytes,
			SplitExplicitLines: true,
		}),
		home: home,
	}
}

func (c cleaner) text(data []byte) []byte {
	masked := secretmask.MaskTokens(c.redactor.RedactDiagnostic(string(data)))
	return []byte(c.hideHome(masked))
}

func (c cleaner) records(data []byte) []byte {
	lines := strings.SplitAfter(string(data), "\n")
	for i, line := range lines {
		record := strings.TrimRight(line, "\r\n")
		lines[i] = c.redactor.RedactDiagnostic(record) + line[len(record):]
	}
	return []byte(c.hideHome(secretmask.MaskTokens(strings.Join(lines, ""))))
}

func (c cleaner) hideHome(text string) string {
	if len(c.home) < 2 {
		return text
	}
	return strings.ReplaceAll(text, c.home, "~")
}
