package redact

import "strings"

// fitsCounted settles a string when every probe byte is held by a registered
// value, so no probe mask can be told from a hit. The registered values are
// taken out of a copy of the redactor and the masks of the rules are counted
// as the growth from a mask of one byte to one of two. Registered spans are
// counted on the text as written; a string that holds one and could be an
// embedded document or needs escaping is withheld, because its values are
// written in other forms there.
func (s *jsonSanitizer) fitsCounted(value string) bool {
	var plain Redactor
	if s.r != nil {
		plain = *s.r
	}
	plain.matcher = nil
	redact := func(mask string) string {
		plain.mask = mask
		return plain.Redact(value)
	}
	short := redact("a")
	ruleMasks := len(redact("aa")) - len(short)
	spans := 0
	if s.r != nil && s.r.matcher != nil {
		spans = len(s.r.registeredSpans(value))
		if spans > 0 && (needsEscaping(value) || strings.ContainsAny(value, "{[")) {
			return false
		}
	}
	masks := ruleMasks + spans
	if masks == 0 {
		return jsonStringLen(short) <= s.left
	}
	extra := s.maskExtra(ruleMasks, "a", short, redact)
	return jsonStringLen(short)+masks*extra <= s.left
}
