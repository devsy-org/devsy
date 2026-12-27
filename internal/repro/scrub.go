package repro

import (
	"strings"

	"github.com/devsy-org/devsy/internal/secretmask"
)

const mask = "***"

func Scrub(text string) string {
	return scrubWith(secretmask.NewRedactor(nil), text)
}

func scrubWith(redactor *secretmask.Redactor, text string) string {
	text = secretmask.MaskTokens(redactor.Redact(text))
	return strings.ToValidUTF8(text, "\uFFFD")
}
