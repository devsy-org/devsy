package redact

import (
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

func (valueOmitted) MarshalJSON() ([]byte, error) {
	return nil, errors.New("no safe value replacement")
}

func (w *valueWalk) takeText(size int) bool {
	if !w.decodedJSON {
		w.inputLeft -= size
	}
	return !w.exhausted()
}

func (w *valueWalk) addString(text string) string {
	w.outputLeft -= jsonStringSize(text)
	return text
}

func jsonStringSize(text string) int {
	if len(text) > maxValueBytes {
		return maxValueBytes + 1
	}
	return jsonStringLen(text)
}

func (w *valueWalk) text(text string, depth int) any {
	if depth == 0 && !w.decodedJSON {
		return w.rootValueText(text)
	}
	if !w.takeText(len(text)) || w.preflight {
		return nil
	}
	if w.decodedJSON && w.redactor.matchesString(text) {
		return w.addString(w.mask())
	}
	return w.renderText(text)
}

func (w *valueWalk) rootValueText(text string) any {
	if w.preflight {
		return nil
	}
	if w.stockSlogMask.value == "" {
		return w.redactor.redactBounded(text)
	}
	if len(text) > maxValueBytes {
		return w.redactor.valueMarkerWith(len(text), w.mask)
	}
	return w.renderText(text)
}

func (w *valueWalk) mask() string {
	if w.stockSlogMask.value != "" {
		return w.stockSlogMask.value
	}
	return w.redactor.valueMask()
}

func (w *valueWalk) renderText(text string) any {
	render := w.redactor.renderValueText
	if w.stockSlogMask.value != "" {
		render = w.renderSlogText
	}
	out, ok := render(text, w.outputLeft)
	if !ok {
		w.outputLeft = -1
		return nil
	}
	return w.addString(out)
}

func (w *valueWalk) renderSlogText(text string, limit int) (string, bool) {
	out, ok := w.redactor.redactValueTextWithMask(text, limit, w.mask, w.stockSlogMask.jsonCost)
	return out, ok && jsonStringSize(out) <= limit
}

func (r *Redactor) renderValueText(text string, limit int) (string, bool) {
	out, ok := r.redactValueText(text, limit)
	return out, ok && jsonStringSize(out) <= limit
}

func (r *Redactor) redactValueText(text string, limit int) (string, bool) {
	return r.normalizedValueMask().redactValueTextWithMask(text, limit, r.valueMask, 0)
}

func (r *Redactor) redactValueTextWithMask(
	text string,
	limit int,
	mask func() string,
	maskCost int,
) (string, bool) {
	normalized := strings.ToValidUTF8(text, utf8Replacement)
	if normalized != text && r.ContainsValue(text) {
		return mask(), true
	}
	s := jsonSanitizer{r: r, left: limit, maskLen: maskCost}
	if !s.redactsDirectly() && !s.fits(normalized) {
		return "", false
	}
	out := s.reuse
	if !s.hasReuse {
		out = s.redactChecked(normalized)
	}
	if valid := strings.ToValidUTF8(out, utf8Replacement); valid != out {
		out = valid
		if r.ContainsValue(out) {
			out = mask()
		}
	}
	return out, true
}

func (r *Redactor) normalizedValueMask() *Redactor {
	if r == nil || len(r.mask) > maxValueBytes || utf8.ValidString(r.mask) {
		return r
	}
	normalized := *r
	normalized.mask = strings.ToValidUTF8(r.mask, utf8Replacement)
	return &normalized
}

func (r *Redactor) valueMask() string {
	mask := r.Mask()
	if len(mask) > maxValueBytes {
		return defaultMask
	}
	mask = strings.ToValidUTF8(mask, utf8Replacement)
	if jsonStringSize(mask) > maxValueBytes {
		return defaultMask
	}
	return mask
}

func (r *Redactor) valueMarker(omitted int) valueOverflow {
	return r.valueMarkerWith(omitted, r.valueMask)
}

func (r *Redactor) valueMarkerWith(omitted int, mask func() string) valueOverflow {
	marker := "[truncated " + strconv.Itoa(omitted) + " bytes]"
	if r.ContainsValue(marker) {
		return valueOverflow(mask())
	}
	return valueOverflow(marker)
}

func (r *Redactor) redactBounded(text string) any {
	if len(text) <= maxValueBytes {
		if out, ok := r.renderValueText(text, maxValueBytes); ok {
			return out
		}
	}
	return r.valueMarker(len(text))
}

func (r *Redactor) guardComposite(value any) any {
	if r == nil || r.matcher == nil || !r.unsafeValue(value) {
		return value
	}
	for _, mask := range []string{r.valueMask(), defaultMask} {
		if r.unsafeValue(mask) {
			continue
		}
		if _, overflow := value.(valueOverflow); overflow {
			return valueOverflow(mask)
		}
		return mask
	}
	return valueOmitted{}
}

func (r *Redactor) unsafeValue(value any) bool {
	if r.matchesRawValue(value) {
		return true
	}
	encoded, err := json.Marshal(value)
	return err != nil || r.ContainsValue(string(encoded)) ||
		r.unsafeUnescapedJSON(value, string(encoded), r.ContainsValue)
}

func (r *Redactor) matchesRawValue(value any) bool {
	switch value := value.(type) {
	case string:
		return r.ContainsValue(value)
	case valueOverflow:
		return r.ContainsValue(string(value))
	case json.RawMessage:
		return r.matchesRawJSON(string(value))
	case []any:
		return slices.ContainsFunc(value, r.matchesRawValue)
	case map[string]any:
		return r.matchesRawObject(value)
	default:
		return false
	}
}

func (r *Redactor) matchesRawObject(value map[string]any) bool {
	for key, child := range value {
		if r.ContainsValue(key) || r.matchesRawValue(child) {
			return true
		}
	}
	return false
}

func (r *Redactor) matchesRawJSON(text string) bool {
	found := r.ContainsValue(text)
	if found {
		return true
	}
	walkJSONTokens(text, func(start, end int) bool {
		found = text[start] == '"' && r.ContainsValue(jsonTokenString(text[start:end]))
		return !found
	})
	return found
}
