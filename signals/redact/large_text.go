package redact

import "strings"

const (
	maxOneShotBytes = 1 << 20
	maxLargeLine    = 64 << 10
	maxLargeMask    = 64
)

func (r *Redactor) redactLargeText(text string) string {
	if !r.canBatchLargeText() || !boundedPlainLines(text) || isUnquotedJSONScalar(text) {
		return r.Mask()
	}
	output := largePlainOutput{input: text}
	for start := 0; start < len(text); {
		batch := largePlainBatch(text[start:])
		if !output.append(start, batch, r.redactText(batch)) {
			return r.Mask()
		}
		start += len(batch)
	}
	if output.buf.Len() == 0 {
		return text
	}
	return output.buf.String()
}

func (r *Redactor) canBatchLargeText() bool {
	return r == nil || r.matcher == nil && !r.foldedHeaders && len(r.Mask()) <= maxLargeMask
}

func largePlainBatch(text string) string {
	if len(text) > maxLargeLine+1 {
		end := strings.LastIndexAny(text[:maxLargeLine+1], "\r\n") + 1
		text = text[:end]
	}
	return text
}

// Exclude syntax that can make redaction depend on text outside a batch.
func boundedPlainLines(text string) bool {
	width := 0
	for i := range len(text) {
		c := text[i]
		switch {
		case c == '\r' || c == '\n':
			width = 0
		case isLargePlainByte(c):
			width++
		default:
			return false
		}
		if width > maxLargeLine {
			return false
		}
	}
	return true
}

func isLargePlainByte(c byte) bool {
	return isAlnum(c) || c == ' ' || c == '\t'
}

func isUnquotedJSONScalar(text string) bool {
	scalar := strings.Trim(text, " \t\r\n")
	switch scalar {
	case "true", "false", "null":
		return true
	case "":
		return false
	}
	var scan jsonScanner
	if scan.startNumber(scalar[0]) != statusOpen {
		return false
	}
	for i := 1; i < len(scalar); i++ {
		scan.number = scan.number.next(scalar[i])
		if scan.number == numNone {
			return false
		}
	}
	return scan.number.terminal()
}

type largePlainOutput struct {
	buf   strings.Builder
	input string
}

func (out *largePlainOutput) append(start int, batch, rendered string) bool {
	if out.buf.Len() == 0 {
		if rendered == batch {
			return true
		}
		out.buf.Grow(len(out.input))
		out.buf.WriteString(out.input[:start])
	}
	if len(rendered) > len(out.input)-out.buf.Len() {
		return false
	}
	out.buf.WriteString(rendered)
	return true
}
