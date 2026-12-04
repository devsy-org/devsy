package diagnosticredact

import (
	"strings"

	"github.com/devsy-org/devsy/logging/redact"
)

func Record(redactor *redact.Redactor, raw string) string {
	return maskDiagnostic(redactor, raw, mainRecord)
}

func Records(redactor *redact.Redactor, raw string) string {
	return maskDiagnostic(redactor, raw, mainRecords)
}

func maskDiagnostic(redactor *redact.Redactor, raw string, fallback maskRecord) string {
	if redactor == nil {
		return raw
	}
	class := classifyLabels(raw)
	if class == labelFree {
		return fallback(redactor, raw)
	}
	registered := redactor.RedactRegistered(raw)
	if opener := strings.IndexAny(raw, "{["); opener >= 0 {
		return retainedPrefix(redactor.Mask(), raw[:opener], registered, raw != registered)
	}
	if class == unclassifiedLabel {
		return redactor.Mask()
	}
	return maskNonCandidate(redactor, raw, registered, fallback)
}

type maskRecord func(*redact.Redactor, string) string

func retainedPrefix(mask, prefix, registered string, changed bool) string {
	// An unchanged-looking prefix can include the start of a replacement marker.
	if changed &&
		(!strings.HasPrefix(registered, prefix) || strings.IndexByte(prefix, mask[0]) >= 0) {
		return mask
	}
	// A header or URL can begin before the opener and end inside the omitted tail.
	if strings.ContainsAny(prefix, "@\"'\\") || strings.Contains(prefix, "://") ||
		classifyLabels(prefix) != labelFree {
		return mask
	}
	return prefix + mask
}

func maskNonCandidate(
	redactor *redact.Redactor,
	raw, registered string,
	fallback maskRecord,
) string {
	edits := redactor.DiagnosticFieldEdits(raw)
	if len(edits) == 0 {
		return fallback(redactor, raw)
	}
	if raw != registered || edits[0].Start == 0 && edits[0].End == len(raw) {
		return redactor.Mask()
	}
	return fallback(redactor, applyFieldEdits(raw, edits))
}

func applyFieldEdits(raw string, edits []redact.DiagnosticFieldEdit) string {
	var out strings.Builder
	from := 0
	for _, edit := range edits {
		out.WriteString(raw[from:edit.Start])
		out.WriteString(edit.Replacement)
		from = edit.End
	}
	out.WriteString(raw[from:])
	return out.String()
}
