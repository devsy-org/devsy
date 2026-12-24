package redact

import (
	"regexp"
	"slices"
	"strings"
)

const (
	defaultMask               = "***"
	minEnvironmentSecretBytes = 4
	lineBreak                 = `(?:\r\n|\r|\n)`
	authorizationScheme       = `(?:basic|bearer)\b`
)

type Options struct {
	Values                    []string
	Environment               []string
	AdditionalEnvironmentKeys []string
	Mask                      string
	MinExplicitBytes          int
	SplitExplicitLines        bool
}

type Redactor struct {
	values        []string
	matcher       *byteMatcher
	escaped       *lazyEscapedMatcher
	maxLength     int
	mask          string
	authorityURLs bool
	foldedHeaders bool
}

var (
	urlPattern          = regexp.MustCompile(`(?i)([a-z][a-z0-9+.-]*://)[^\r\n]*@`)
	authorityURLPattern = regexp.MustCompile(`(?i)([a-z][a-z0-9+.-]*://)[^/\s\x0b\x85\pZ?#"<>]*@`)
	foldTailPattern     = regexp.MustCompile(
		`(?i)^` + lineBreak + `[ \t]*` + authorizationScheme + `[^\r\n]*(?:` + lineBreak + `[ \t]+[^ \t\r\n][^\r\n]*)*`,
	)
	indentedFoldTail = regexp.MustCompile(`^(?:` + lineBreak + `[ \t]+[^ \t\r\n][^\r\n]*)*`)
	memberFoldTail   = regexp.MustCompile(
		`(?i)^(?:` + lineBreak + `[ \t]*` + authorizationScheme + `)?[^\r\n]*(?:` +
			lineBreak + `[ \t]+[^ \t\r\n][^\r\n]*)*`,
	)
)

func New(opts Options) *Redactor {
	mask := opts.Mask
	if mask == "" {
		mask = defaultMask
	}
	collector := valueCollector{
		values: make([]string, 0, len(opts.Values)+len(opts.Environment)),
		seen:   make(map[string]struct{}),
	}
	collector.explicit(opts.Values, max(opts.MinExplicitBytes, 1), opts.SplitExplicitLines)
	collector.environment(opts.Environment, opts.AdditionalEnvironmentKeys)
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

func (c *valueCollector) explicit(values []string, minimum int, splitLines bool) {
	for _, value := range values {
		c.add(value, minimum)
		if splitLines {
			for _, line := range strings.Split(value, "\n") {
				c.add(line, minimum)
			}
		}
	}
}

func (c *valueCollector) environment(entries, additionalKeys []string) {
	for _, entry := range entries {
		key, value, ok := strings.Cut(entry, "=")
		if ok && sensitiveEnvironmentValue(key, value, additionalKeys) {
			c.add(value, 1)
		}
	}
}

func FromEntries(entries []string) *Redactor {
	values := make([]string, 0, len(entries))
	for _, entry := range entries {
		_, value, ok := strings.Cut(entry, "=")
		if ok && value != "" {
			values = append(values, value)
		}
	}
	return New(Options{Values: values})
}

func Combine(redactors ...*Redactor) *Redactor {
	var values []string
	for _, redactor := range redactors {
		if redactor != nil {
			values = append(values, redactor.values...)
		}
	}
	return New(Options{Values: values})
}

func (r *Redactor) Redact(value string) string {
	return r.redactWithJSONPolicy(value, logJSONCredentialField)
}

func (r *Redactor) RedactDiagnostic(value string) string {
	if len(value) > streamLineLimit && !strings.ContainsAny(value, "\r\n:=") {
		stream := NewDiagnosticStream(r)
		if stream.keepPlain && isPlainStart("", value[:streamLineLimit]) {
			return stream.RedactChunk(value) + stream.Flush()
		}
	}
	var diagnostic Redactor
	if r != nil {
		diagnostic = *r
	}
	diagnostic.authorityURLs, diagnostic.foldedHeaders = true, true
	return diagnostic.Redact(value)
}

func (r *Redactor) MaskCredentialField(key string) (string, bool) {
	if exactCredentialName(key) {
		return r.Mask(), true
	}
	return "", false
}

func (r *Redactor) RedactField(key, value string) string {
	if mask, sensitive := r.MaskCredentialField(key); sensitive {
		return mask
	}
	return r.sanitizeString(value)
}

func (r *Redactor) ContainsValue(value string) bool {
	if r == nil || r.matcher == nil {
		return false
	}
	root := r.matcher.forward
	state := root
	for i := range len(value) {
		state = transition(root, state, value[i])
		if state.longest > 0 {
			return true
		}
	}
	return false
}

func newRedactor(values []string, mask string) *Redactor {
	r := &Redactor{values: values, mask: mask}
	if len(values) == 0 {
		return r
	}
	r.matcher = newByteMatcher(values)
	r.escaped = &lazyEscapedMatcher{values: values}
	for _, value := range values {
		r.maxLength = max(r.maxLength, len(value))
	}
	return r
}

var guardedEnvironmentMarkers = []string{"JWT", "PASSPHRASE"}

var unguardedEnvironmentMarkers = slices.DeleteFunc(
	slices.Clone(sensitiveKeyMarkers),
	func(marker string) bool {
		return slices.Contains(guardedEnvironmentMarkers, marker)
	},
)

func sensitiveEnvironmentValue(key, value string, additional []string) bool {
	key = strings.ToUpper(key)
	if slices.ContainsFunc(additional, func(extra string) bool {
		return strings.EqualFold(key, extra)
	}) {
		return true
	}
	if isTrivialValue(value) {
		return false
	}
	if hasEnvironmentMarker(key, unguardedEnvironmentMarkers) {
		return true
	}
	return hasEnvironmentMarker(key, guardedEnvironmentMarkers) && !namesLocation(key)
}

func hasEnvironmentMarker(key string, markers []string) bool {
	for _, marker := range markers {
		if strings.Contains(key, marker) {
			return true
		}
	}
	return false
}

func namesLocation(key string) bool {
	return strings.HasSuffix(key, "_FILE") || strings.HasSuffix(key, "_PATH") ||
		strings.HasSuffix(key, "_DIR")
}

func isTrivialValue(value string) bool {
	if len(value) < minEnvironmentSecretBytes {
		return true
	}
	switch strings.ToLower(value) {
	case "true", "false", "null":
		return true
	default:
		return false
	}
}

func (r *Redactor) Mask() string {
	if r == nil || r.mask == "" {
		return defaultMask
	}
	return r.mask
}

func (r *Redactor) redactWithJSONPolicy(value string, credentialField jsonCredentialField) string {
	if result, ok := r.redactJSON(value, credentialField); ok {
		return result
	}
	return r.redactText(value)
}

type textMatches struct {
	matches [][]int
	trim    int
}

func (m *textMatches) lengthAt(index int) int {
	if len(m.matches) == 0 || m.matches[0][3] != index {
		return 0
	}
	end := m.matches[0][1] - m.trim
	m.matches = m.matches[1:]
	return end - index
}

// foldKind tells what a member that is not closed takes from the lines after
// it: nothing, the indented lines, or also a Basic or Bearer line.
type foldKind uint8

const (
	foldNone foldKind = iota
	foldIndented
	foldScheme
)

// coveredRun is the text a kept member already covers. A member that starts
// inside it on the last covered line may still fold lines past the end, so one
// member of each kind is tried per covered end. The kind is read from the
// start of the value, which keeps a line of many members linear.
type coveredRun struct {
	end       int
	lineStart int
	tried     [foldScheme + 1]bool
}

func (c *coveredRun) set(end int) {
	c.end, c.lineStart, c.tried = end, -2, [foldScheme + 1]bool{}
}

// reach returns how far a member that starts inside the run extends it.
func (c *coveredRun) reach(value, mask string, match *fieldSpan, mode fieldMaskMode) int {
	if c.lineStart == -2 {
		c.lineStart = strings.LastIndexAny(value[:c.end], "\r\n")
	}
	if match.label < c.lineStart || c.tried[foldScheme] {
		return c.end
	}
	kind := coveredFold(value, match)
	if kind == foldNone || c.tried[kind] {
		return c.end
	}
	if !memberToMask(value, mask, match, mode) {
		return c.end
	}
	c.tried[kind] = true
	return match.end
}

// coveredFold classifies a member from its first bytes, without looking for
// the end of the line.
func coveredFold(value string, match *fieldSpan) foldKind {
	if match.end > match.start {
		return closedValueFold(value, match)
	}
	start := match.start
	if atLineEnd(value, start) || emptyEscapedAt(value, start, match.quoteWidth) ||
		openQuotedValue(value[start:], match.quoteWidth) {
		return foldScheme
	}
	return foldIndented
}

// closedValueFold classifies a member whose quoted value closes on the line.
func closedValueFold(value string, match *fieldSpan) foldKind {
	next := match.end
	for next < len(value) && (value[next] == ' ' || value[next] == '\t') {
		next++
	}
	switch {
	case next < len(value) && strings.IndexByte(",}]\r\n", value[next]) < 0:
		return foldIndented
	case atLineEnd(value, next) && emptyQuoted(value[match.start:match.end]):
		return foldScheme
	}
	return foldNone
}

func emptyQuoted(text string) bool {
	return text == `""` || text == "''"
}

func emptyEscapedAt(value string, start, nameWidth int) bool {
	end := emptyEscapedEnd(value[start:], nameWidth)
	if end == 0 {
		return false
	}
	return atLineEnd(value, skipFieldSpace(value, start+end))
}

type fieldMaskMode uint8

const (
	maskPlainField fieldMaskMode = iota
	maskFoldedField
	maskCompleteFold
)

// memberToMask frames a member and reports whether it needs masking. Complete
// fold mode checks the continuation even if the first line is already masked.
func memberToMask(value, mask string, match *fieldSpan, mode fieldMaskMode) bool {
	kind := foldNone
	if mode != maskPlainField {
		kind = coveredFold(value, match)
	}
	needsMask := memberValueEnd(value, mask, match, mode)
	if kind == foldNone || (!needsMask && mode != maskCompleteFold) {
		return needsMask
	}
	return foldMember(value, match, kind) || needsMask
}

// memberValueEnd sets the end of a member match and reports false when its
// value is already the mask.
func memberValueEnd(value, mask string, match *fieldSpan, mode fieldMaskMode) bool {
	if match.end > match.start {
		match.end = memberEnd(value, match.end)
		return !maskedQuoted(value[match.start:match.end], mask)
	}
	masked := maskedBare(value[match.start:], mask)
	if masked && mode != maskCompleteFold {
		return false
	}
	match.end = lineEnd(value, match.start)
	width := 2
	if mode != maskPlainField {
		width = match.quoteWidth
	}
	if end := emptyEscapedEnd(value[match.start:match.end], width); end != 0 &&
		skipFieldSpace(value, match.start+end) == match.end {
		match.end = match.start + end
	}
	return !masked
}

// foldMember extends a member whose value is empty or not closed, such as a
// bare or truncated one, over the indented lines that follow it. An empty
// member, or one whose quoted value is still open, also takes a Basic or
// Bearer line, as an empty header does.
func foldMember(value string, match *fieldSpan, kind foldKind) bool {
	end := skipFieldSpace(value, match.end)
	if !atLineEnd(value, end) {
		return false
	}
	tail := indentedFoldTail
	if kind == foldScheme {
		tail = memberFoldTail
	}
	match.end = end + tail.FindStringIndex(value[end:])[1]
	return match.end > end
}

// maskedQuoted reports a quoted value, in either quote style, that holds only
// the mask.
func maskedQuoted(text, mask string) bool {
	quote := text[0]
	return len(text) == len(mask)+2 && (quote == '"' || quote == '\'') &&
		text[len(text)-1] == quote && text[1:len(text)-1] == mask
}

// maskedBare reports a bare value that is the mask alone, or the mask followed
// by the end of the value or of a member. Anything else after the mask, such as
// more value text, is part of the secret.
func maskedBare(text, mask string) bool {
	rest, found := strings.CutPrefix(text, mask)
	if !found {
		return false
	}
	rest = strings.TrimLeft(rest, " \t")
	if rest == "" || strings.IndexByte("}]\r\n", rest[0]) >= 0 {
		return true
	}
	if rest[0] != ',' {
		return false
	}
	rest = strings.TrimLeft(rest[1:], " \t")
	return rest == "" || strings.IndexByte("\r\n}]", rest[0]) >= 0 ||
		bareMaskSibling.MatchString(rest)
}

func lineEnd(value string, from int) int {
	if line := strings.IndexAny(value[from:], "\r\n"); line >= 0 {
		return from + line
	}
	return len(value)
}

func atLineEnd(value string, index int) bool {
	return index == len(value) || value[index] == '\r' || value[index] == '\n'
}

func memberEnd(value string, end int) int {
	next := end
	for next < len(value) && (value[next] == ' ' || value[next] == '\t') {
		next++
	}
	if next == len(value) || strings.IndexByte(",}]\r\n", value[next]) >= 0 {
		return end
	}
	return lineEnd(value, next)
}

type textWriter struct {
	result  strings.Builder
	text    string
	mask    string
	lengths []int
	urls    textMatches
	from    int
	covered int
}

func (w *textWriter) add(start, end int, quote byte) {
	w.advance(start)
	w.maskRange(start, end, quote)
}

func (w *textWriter) advance(end int) {
	if len(w.urls.matches) == 0 && w.from >= len(w.lengths) {
		return
	}
	for i := w.from; i < end; i++ {
		length := w.urls.lengthAt(i)
		if i < len(w.lengths) {
			length = max(length, w.lengths[i])
		}
		if length > 0 {
			w.maskRange(i, i+length, 0)
		}
	}
	w.from = max(w.from, end)
}

func (w *textWriter) maskRange(start, end int, quote byte) {
	if start >= w.covered {
		if w.result.Cap() == 0 {
			w.result.Grow(len(w.text) - (end - start) + 2*len(w.mask))
		}
		w.result.WriteString(w.text[w.covered:start])
		writeFieldMask(&w.result, w.mask, quote)
	}
	w.covered = max(w.covered, end)
}

func (r *Redactor) redactText(value string) string {
	writer := textWriter{
		text: value, mask: r.Mask(),
		lengths: r.matchLengths(value, len(value)),
		urls:    r.textURLs(value),
	}
	r.scanFieldSpans(value, writer.add)
	writer.advance(len(value))
	if writer.result.Len() != 0 {
		writer.result.WriteString(value[writer.covered:])
		value = writer.result.String()
	}
	if r.matchesString(value) {
		return r.Mask()
	}
	return value
}

func writeFieldMask(output *strings.Builder, mask string, quote byte) {
	if quote != 0 {
		output.WriteByte(quote)
	}
	output.WriteString(mask)
	if quote != 0 {
		output.WriteByte(quote)
	}
}

func (r *Redactor) textURLs(value string) textMatches {
	if strings.IndexByte(value, '@') < 0 {
		return textMatches{}
	}
	url := urlPattern
	if r != nil && r.authorityURLs {
		url = authorityURLPattern
	}
	return textMatches{matches: url.FindAllStringSubmatchIndex(value, -1), trim: 1}
}
