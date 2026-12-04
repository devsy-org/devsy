package redact

import (
	"cmp"
	"slices"
	"strings"
)

const maxDiagnosticFieldBytes = 64 << 10

// DiagnosticFieldEdit replaces text[Start:End] with Replacement. Start and End
// are byte offsets in the original text, and Replacement contains only the mask
// and any quotes needed for its framing.
type DiagnosticFieldEdit struct {
	Start       int
	End         int
	Replacement string
}

// DiagnosticFieldEdits returns ordered, non-overlapping credential field edits
// for unstructured diagnostic text, including folded values. The caller provides
// a complete text span and handles structured records, registered values and URLs
// separately. A span larger than 64 KiB receives one whole-span mask without
// scanning. Fields already masked in full need no edit.
func (r *Redactor) DiagnosticFieldEdits(text string) []DiagnosticFieldEdit {
	mask := r.Mask()
	if len(text) > maxDiagnosticFieldBytes {
		return []DiagnosticFieldEdit{{End: len(text), Replacement: mask}}
	}
	edits := diagnosticFieldEdits{mask: mask}
	scan := fieldScan{text: text, mask: mask, folded: true, completeFolds: true, emit: edits.add}
	scan.scan()
	return normalizeDiagnosticFieldEdits(edits.ranges)
}

type diagnosticFieldEdits struct {
	mask   string
	quoted map[byte]string
	ranges []DiagnosticFieldEdit
}

func (e *diagnosticFieldEdits) add(start, end int, quote byte) {
	e.ranges = append(e.ranges, DiagnosticFieldEdit{
		Start: start, End: end, Replacement: e.replacement(quote),
	})
}

func (e *diagnosticFieldEdits) replacement(quote byte) string {
	if quote == 0 {
		return e.mask
	}
	if replacement, ok := e.quoted[quote]; ok {
		return replacement
	}
	if e.quoted == nil {
		e.quoted = make(map[byte]string)
	}
	var output strings.Builder
	writeFieldMask(&output, e.mask, quote)
	replacement := output.String()
	e.quoted[quote] = replacement
	return replacement
}

func normalizeDiagnosticFieldEdits(edits []DiagnosticFieldEdit) []DiagnosticFieldEdit {
	slices.SortStableFunc(edits, func(a, b DiagnosticFieldEdit) int {
		return cmp.Compare(a.Start, b.Start)
	})
	ordered := edits[:0]
	for _, edit := range edits {
		if n := len(ordered); n > 0 && edit.Start < ordered[n-1].End {
			ordered[n-1].End = max(ordered[n-1].End, edit.End)
		} else {
			ordered = append(ordered, edit)
		}
	}
	return ordered
}
