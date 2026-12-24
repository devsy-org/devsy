package redact

// redactsDirectly reports that a string is redacted with the real mask without
// a check first: the mask is short, so the output is bounded by the input and
// is charged as it stands, or the redactor only measures, or a check above has
// bounded the output. The check costs three more redactions of the string, and
// each one redacts the documents nested in it by the same rule, so the work
// multiplied with every level.
func (s *jsonSanitizer) redactsDirectly() bool {
	return s.r == nil || s.r.probe || s.r.sized || len(s.r.mask) <= sanitizeJSONDirectMask
}

// redactSized redacts a string that fits the budget, with a copy of the
// redactor that marks the strings nested in it as sized.
func (s *jsonSanitizer) redactSized(value string) string {
	if s.r == nil {
		return s.r.Redact(value)
	}
	sized := *s.r
	sized.sized = true
	return sized.Redact(value)
}

// redactChecked redacts a string, copying the redactor only when a check
// bounded the output: with a short mask the output is bounded by the input, and
// the copy that marks nested strings as sized would only cost an allocation per
// string.
func (s *jsonSanitizer) redactChecked(value string) string {
	if s.redactsDirectly() {
		return s.r.Redact(value)
	}
	return s.redactSized(value)
}

func (s *jsonSanitizer) str(value string) string {
	if s.r.matchesString(value) {
		return s.mask()
	}
	s.hasReuse = false
	if !s.redactsDirectly() && !s.fits(value) {
		s.left = -1
		return value
	}
	out := s.reuse
	if !s.hasReuse || (s.r != nil && s.r.noReuse) {
		out = s.redactChecked(value)
	}
	s.left -= jsonStringLen(out)
	return out
}
