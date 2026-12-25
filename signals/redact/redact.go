package redact

import "strings"

const defaultMask = "***"

// Options configures New. Values are registered from one byte. Environment
// entries register the value of a credential-named variable.
type Options struct {
	Values      []string
	Environment []string
	Mask        string
}

type Redactor struct {
	values        []string
	matcher       *byteMatcher
	maxLength     int
	mask          string
	foldedHeaders bool
	// patternBytes holds every byte of every pattern, in both ASCII cases.
	patternBytes *[256]bool
	// probe marks a copy whose mask only measures an output, and sized a copy
	// whose output a SanitizeJSON check has already bounded. Documents nested
	// in a string either redacts take the output as it comes: a check of their
	// own would repeat every pass of the check above them at each level, and
	// the work would multiply with the levels.
	probe, sized bool
	// noReuse makes a checked string be redacted a second time with the real
	// mask, as before the probe output was reused. Tests compare the two.
	noReuse bool
}

func New(opts Options) *Redactor {
	mask := opts.Mask
	if mask == "" {
		mask = defaultMask
	}
	collector := valueCollector{
		values: make([]string, 0, len(opts.Values)+len(opts.Environment)),
		seen:   make(map[string]struct{}),
	}
	collector.explicit(opts.Values)
	collector.environment(opts.Environment)
	return newRedactor(collector.values, mask)
}

type valueCollector struct {
	values []string
	seen   map[string]struct{}
}

func (c *valueCollector) add(value string, minimum int) {
	if len(value) < minimum {
		return
	}
	if _, ok := c.seen[value]; ok {
		return
	}
	c.seen[value] = struct{}{}
	c.values = append(c.values, strings.Clone(value))
}

func (c *valueCollector) explicit(values []string) {
	for _, value := range values {
		c.add(value, 1)
	}
}

func FromEntries(entries []string) *Redactor {
	collector := valueCollector{
		values: make([]string, 0, len(entries)),
		seen:   make(map[string]struct{}),
	}
	collector.allEnvironment(entries)
	return newRedactor(collector.values, defaultMask)
}

// Combine merges the registered values of the redactors. The result keeps
// their mask when every non-nil input uses the same one, and the default mask
// otherwise.
func Combine(redactors ...*Redactor) *Redactor {
	var values []string
	mask, seen, same := "", false, true
	for _, redactor := range redactors {
		if redactor == nil {
			continue
		}
		values = append(values, redactor.values...)
		if seen && redactor.Mask() != mask {
			same = false
		}
		mask, seen = redactor.Mask(), true
	}
	opts := Options{Values: values}
	if same {
		opts.Mask = mask
	}
	return New(opts)
}

func (r *Redactor) Redact(value string) string {
	if len(value) > maxOneShotBytes {
		return r.redactLargeText(value)
	}
	if result, ok := r.redactJSON(value); ok {
		return result
	}
	if result, ok := r.redactDocuments(value); ok {
		return result
	}
	return r.redactText(value)
}

// IsCredentialKey reports whether key names a credential, so its value is
// masked whole.
func IsCredentialKey(key string) bool {
	return credentialKey(key)
}

func (r *Redactor) RedactField(key, value string) string {
	if IsCredentialKey(key) {
		return r.Mask()
	}
	return r.sanitizeString(value)
}

func (r *Redactor) ContainsValue(value string) bool {
	if r == nil || r.matcher == nil {
		return false
	}
	scan := r.matcher.start()
	for i := range len(value) {
		scan = r.matcher.advance(scan, value[i])
		if scan.longest() > 0 {
			return true
		}
	}
	return false
}

func markPatternByte(bytes *[256]bool, c byte) {
	bytes[c] = true
	if isLetter(c) {
		bytes[c|0x20], bytes[c&^0x20] = true, true
	}
}

func newRedactor(values []string, mask string) *Redactor {
	r := &Redactor{values: values, mask: mask}
	if len(values) == 0 {
		return r
	}
	patterns, folded := foldedPatternSet(values)
	r.matcher = newByteMatcher(patterns, folded)
	r.patternBytes = new([256]bool)
	for _, pattern := range patterns {
		r.maxLength = max(r.maxLength, len(pattern))
		for i := range len(pattern) {
			markPatternByte(r.patternBytes, pattern[i])
		}
	}
	return r
}

func (r *Redactor) Mask() string {
	if r == nil || r.mask == "" {
		return defaultMask
	}
	return r.mask
}

func (r *Redactor) redactText(value string) string {
	value = applySpans(value, r.textSpans(value), r.Mask())
	if r.matchesString(value) {
		return r.Mask()
	}
	return value
}
