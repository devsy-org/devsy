package redact

import (
	"regexp"
	"strings"
)

var bareMaskSibling = regexp.MustCompile(
	`^(?:"(?:[^"\\\r\n]|\\[^\r\n])*"|'(?:[^'\\\r\n]|\\[^\r\n])*'|` +
		`\\"(?:[^\\\r\n]|\\\\\\"|\\\\|\\[^"\\\r\n])*\\")[ \t]*[:=]`,
)

func openQuotedValue(text string, nameWidth int) bool {
	if text == "" {
		return false
	}
	if fieldValueQuote(text[0]) {
		return quotedEnd(text, 0) == 0
	}
	width := escapedValueWidth(text, nameWidth)
	return width != 0 && escapedQuoteEnd(text, width) == 0
}

func emptyMemberValue(text string, nameWidth int) bool {
	end := emptyEscapedEnd(text, nameWidth)
	return emptyQuoted(text) || end != 0 && end == len(text)
}

func emptyEscapedEnd(text string, nameWidth int) int {
	width := escapedValueWidth(text, nameWidth)
	if width == 0 || !hasEscapedQuoteWidth(text[width:], width) {
		return 0
	}
	return 2 * width
}

func escapedValueWidth(text string, nameWidth int) int {
	if strings.HasPrefix(text, `\"`) {
		return 2
	}
	if nameWidth > 2 && hasEscapedQuoteWidth(text, nameWidth) {
		return nameWidth
	}
	return 0
}

func hasEscapedQuoteWidth(text string, width int) bool {
	return len(text) >= width && text[width-1] == '"' && escapedQuoteWidth(text[:width]) == width
}

func escapedQuoteWidth(text string) int {
	if text == "" || text[0] != '\\' {
		return 0
	}
	rest := strings.TrimLeft(text, `\`)
	width := len(text) - len(rest) + 1
	if rest == "" || rest[0] != '"' || width&(width-1) != 0 {
		return 0
	}
	return width
}

func escapedQuoteEnd(text string, width int) int {
	for from := width; from < len(text); {
		index := strings.IndexAny(text[from:], "\\\r\n")
		if index < 0 || text[from+index] != '\\' {
			break
		}
		slashes := text[from+index:]
		rest := strings.TrimLeft(slashes, `\`)
		run := len(slashes) - len(rest)
		from += index + run
		// Each encoded backslash pair before the delimiter adds two quote widths.
		if strings.HasPrefix(rest, `"`) && run%width == width-1 && run/width%2 == 0 {
			return from + 1
		}
	}
	return 0
}

func deepMemberSibling(text string) bool {
	text = text[skipFieldSpace(text, 0):]
	if !strings.HasPrefix(text, `\\\`) {
		return false
	}
	width := escapedQuoteWidth(text)
	if width <= 2 {
		return false
	}
	end := escapedQuoteEnd(text, width)
	if end == 0 {
		return false
	}
	rest := strings.TrimLeft(text[end:], " \t")
	return rest != "" && (rest[0] == ':' || rest[0] == '=')
}
