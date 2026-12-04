package diagnosticredact

import (
	"strings"
	"unicode"

	"github.com/devsy-org/devsy/logging/redact"
)

const labelProbeBytes = 256

var escapedDelimiters = strings.NewReplacer(
	`\u003a`, ":", `\u003A`, ":", `\u003d`, "=", `\u003D`, "=", `\u0022`, `"`,
)

var diagnosticLabelPolicy = redact.New(redact.Options{})

type labelClass uint8

const (
	labelFree labelClass = iota
	sensitiveLabel
	wideLabel
	unclassifiedLabel
)

// IsLabelFree reports whether the original capture can use the legacy redactor.
func IsLabelFree(raw string) bool {
	return classifyLabels(raw) == labelFree
}

func classifyLabels(raw string) labelClass {
	class := scanLabels(raw)
	if class == unclassifiedLabel || !strings.Contains(raw, `\u00`) {
		return class
	}
	normalized := escapedDelimiters.Replace(raw)
	if normalized != raw && scanLabels(normalized) != labelFree {
		return unclassifiedLabel
	}
	return class
}

func scanLabels(text string) labelClass {
	// Only the prefix before any quote or escape is proven bare from the start.
	bareEnd := strings.IndexAny(text, "\"'\\")
	if bareEnd < 0 {
		bareEnd = len(text)
	}
	class := labelFree
	var probe labelProbe
	for from := 0; from < len(text); {
		offset := strings.IndexAny(text[from:], `:=\`)
		if offset < 0 {
			break
		}
		at := from + offset
		from = at + 1
		if text[at] == '\\' {
			from = len(text) - len(strings.TrimLeft(text[from:], `\`))
		}
		class = max(class, classifyLabelSite(text[:at], text[at], &probe, bareEnd))
		if class == unclassifiedLabel {
			return class
		}
	}
	return class
}

func classifyLabelSite(
	prefix string,
	delimiter byte,
	probe *labelProbe,
	bareEnd int,
) labelClass {
	label, width := labelContext(prefix, bareEnd)
	if width == unclassifiedLabel {
		return width
	}
	if delimiter == '\\' {
		return classifyEscape(prefix, label, probe)
	}
	if width == wideLabel || !probe.matches(label, delimiter) {
		return max(width, classifyUncertainSuffix(prefix, delimiter, probe))
	}
	if crossesLine(prefix) {
		return unclassifiedLabel
	}
	return sensitiveLabel
}

func classifyEscape(prefix, label string, probe *labelProbe) labelClass {
	// The escape may introduce whitespace, quotes or a delimiter.
	if probe.matches(label, ':') {
		return unclassifiedLabel
	}
	return classifyUncertainSuffix(prefix, ':', probe)
}

func classifyUncertainSuffix(prefix string, delimiter byte, probe *labelProbe) labelClass {
	window := prefix[max(0, len(prefix)-labelProbeBytes):]
	trimmed := strings.TrimRightFunc(window, uncertainSeparatorRune)
	if trimmed == window {
		return labelFree
	}
	label, _ := labelContext(trimmed, -1)
	if probe.matches(label, delimiter) {
		return unclassifiedLabel
	}
	return labelFree
}

func uncertainSeparatorRune(r rune) bool {
	return !strings.ContainsRune(`"'.-_`, r) &&
		(unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r) || unicode.IsControl(r))
}

type labelProbeEntry struct {
	name      string
	delimiter byte
	sensitive bool
}

type labelProbe struct {
	entries [8]labelProbeEntry
	next    int
}

func (p *labelProbe) matches(name string, delimiter byte) bool {
	for _, entry := range p.entries {
		if entry.delimiter == delimiter && entry.name == name {
			return entry.sensitive
		}
	}
	sensitive := sharedLabel(name, delimiter)
	p.entries[p.next] = labelProbeEntry{name: name, delimiter: delimiter, sensitive: sensitive}
	p.next = (p.next + 1) % len(p.entries)
	return sensitive
}

func crossesLine(prefix string) bool {
	window := prefix[max(0, len(prefix)-labelProbeBytes):]
	return strings.ContainsAny(window[len(strings.TrimRight(window, " \t\r\n")):], "\r\n")
}

func labelContext(prefix string, bareEnd int) (string, labelClass) {
	start := max(0, len(prefix)-labelProbeBytes)
	window := strings.TrimRight(prefix[start:], " \t\r\n")
	if start == 0 {
		return localLabel(window), labelFree
	}
	boundary := strings.LastIndexAny(window, "{}[],\r\n")
	if boundary >= 0 {
		return punctuationLabel(window, boundary, start+boundary <= bareEnd)
	}
	if window == "" || crossesLine(prefix) {
		return "", unclassifiedLabel
	}
	if len(prefix) <= bareEnd {
		if start := strings.LastIndexAny(window, " \t") + 1; start > 0 {
			return window[start:], labelFree
		}
	}
	return window, wideLabel
}

func localLabel(window string) string {
	return window[strings.LastIndexAny(window, "{}[],\r\n")+1:]
}

func punctuationLabel(window string, boundary int, trusted bool) (string, labelClass) {
	if !trusted {
		return "", unclassifiedLabel
	}
	return window[boundary+1:], labelFree
}

func sharedLabel(label string, delimiter byte) bool {
	// A synthetic unmasked value also tests labels whose real value is already masked.
	probe := label + string(delimiter) + ` "diagnostic label probe"`
	for _, edit := range diagnosticLabelPolicy.DiagnosticFieldEdits(probe) {
		// A whole-span edit is unclassified and must also fail closed.
		if edit.Start == 0 && edit.End == len(probe) || edit.End > len(label)+1 {
			return true
		}
	}
	return false
}
