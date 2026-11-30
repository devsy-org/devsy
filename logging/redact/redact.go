package redact

import (
	"regexp"
	"strings"
)

const (
	defaultMask         = "***"
	lineBreak           = `(?:\r\n|\r|\n)`
	authorizationScheme = `(?:basic|bearer)\b`
)

// credentialFields is the one list of header and member names whose values
// are always masked, in text, in decoded JSON and in structured log fields.
var credentialFields = []string{
	"Authorization", "Proxy-Authorization", "Cookie", "Set-Cookie", "Cookie2", "Set-Cookie2",
	"X-Api-Key", "X-Auth-Token", "X-Amz-Security-Token",
}

var headerStart = `(?i)\b((?:` + credentialFieldPattern() + `)[ \t]*[:=][ \t]*)`

// memberStart matches a quoted or escaped credential name and its colon or
// equals sign, as in logged JSON and map dumps. A quoted value is masked alone.
// Any other value, including one after an escaped name, is masked through the
// end of the line because its framing is not known.
var memberStart = `(?i)((?:["']|\\")(?:` + credentialFieldPattern() + `)(?:["']|\\")[ \t]*[:=][ \t]*)`

const memberQuotedValue = `(?:"(?:[^"\\\r\n]|\\[^\r\n])*"|'(?:[^'\\\r\n]|\\[^\r\n])*')?`

func credentialFieldPattern() string {
	names := make([]string, len(credentialFields))
	for i, name := range credentialFields {
		names[i] = regexp.QuoteMeta(name)
	}
	return strings.Join(names, "|")
}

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
	memberPattern       = regexp.MustCompile(memberStart + memberQuotedValue)
	headerStartPattern  = regexp.MustCompile(headerStart)
	nextMemberKey       = regexp.MustCompile(
		`^(?:"(?:[^"\\\r\n]|\\[^\r\n])*"|'(?:[^'\\\r\n]|\\[^\r\n])*'|` +
			`\\"(?:[^\\\r\n]|\\\\\\"|\\\\|\\[^"\\\r\n])*\\")[ \t]*[:=]`,
	)
	foldTailPattern = regexp.MustCompile(
		`(?i)^` + lineBreak + `[ \t]*` + authorizationScheme + `[^\r\n]*(?:` + lineBreak + `[ \t]+[^ \t\r\n][^\r\n]*)*`,
	)
	emptyHeaderAtEnd  = regexp.MustCompile(headerStart + `$`)
	emptyMemberAtEnd  = regexp.MustCompile(memberStart + `(?:""|''|\\"\\")?[ \t]*$`)
	closedQuotePrefix = regexp.MustCompile(
		`^(?:"(?:[^"\\\r\n]|\\[^\r\n])*"|'(?:[^'\\\r\n]|\\[^\r\n])*')`,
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
		if ok && sensitiveKey(key, additionalKeys) {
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
	if result, ok := r.redactJSON(value); ok {
		return result
	}
	return r.redactText(value)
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
	for _, name := range credentialFields {
		if strings.EqualFold(key, name) {
			return r.Mask(), true
		}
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

func sensitiveKey(key string, additional []string) bool {
	key = strings.ToUpper(key)
	for _, marker := range []string{
		"PASSWORD", "PASSWD", "TOKEN", "SECRET", "API_KEY", "APIKEY",
		"AUTH", "CREDENTIAL", "PRIVATE_KEY", "ACCESS_KEY",
	} {
		if strings.Contains(key, marker) {
			return true
		}
	}
	for _, extra := range additional {
		if strings.EqualFold(key, extra) {
			return true
		}
	}
	return false
}

func (r *Redactor) Mask() string {
	if r == nil || r.mask == "" {
		return defaultMask
	}
	return r.mask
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

func (r *Redactor) textPatterns(value string) (urls, headers textMatches) {
	url := urlPattern
	if r != nil && r.authorityURLs {
		url = authorityURLPattern
	}
	return textMatches{matches: url.FindAllStringSubmatchIndex(value, -1), trim: 1},
		textMatches{matches: r.headerMatches(value)}
}

// headerMatches finds the credential headers and members of a text, in order
// of their capture ends.
func (r *Redactor) headerMatches(value string) [][]int {
	members := r.unmaskedMembers(value)
	folded := r != nil && r.foldedHeaders
	found := mergeMatches(scanHeaders(value, members, folded), members)
	if folded {
		found = extendEmptyFolds(value, found)
	}
	return found
}

// scanHeaders finds header labels and extends each to the end of its line, or
// of its fold. A label inside a member is part of that member's value, so the
// scan goes on after the member rather than letting the label start a match
// that runs past the value's closing quote.
func scanHeaders(value string, members [][]int, folded bool) [][]int {
	starts := headerStartPattern.FindAllStringSubmatchIndex(value, -1)
	headers := starts[:0]
	covered, next := 0, 0
	for _, start := range starts {
		if start[0] < covered || startsInsideName(value, start[0]) {
			continue
		}
		if insideMember(members, &next, start[0]) {
			continue
		}
		if folded {
			start[1] += memberFoldTail.FindStringIndex(value[start[1]:])[1]
		} else {
			start[1] = lineEnd(value, start[1])
		}
		headers = append(headers, start)
		covered = start[1]
	}
	return headers
}

// insideMember moves next past the members that end before at and reports
// whether the one it stops at covers at.
func insideMember(members [][]int, next *int, at int) bool {
	for *next < len(members) && members[*next][1] <= at {
		*next++
	}
	return *next < len(members) && members[*next][0] <= at
}

// startsInsideName reports a match that follows a hyphen, so it ends a longer
// header name such as Previous-X-Api-Key and is not a credential header.
func startsInsideName(value string, at int) bool {
	return at > 0 && value[at-1] == '-'
}

// extendEmptyFolds merges overlapping matches and covers the Basic or Bearer
// value after an empty credential assignment that ends a fold, such as an
// indented one inside a Cookie value.
func extendEmptyFolds(value string, matches [][]int) [][]int {
	merged := matches[:0]
	for _, match := range matches {
		if last := len(merged) - 1; last >= 0 && match[0] < merged[last][1] {
			if match[1] <= merged[last][1] {
				continue
			}
			merged[last][1] = match[1]
		} else {
			merged = append(merged, match)
		}
		current := merged[len(merged)-1]
		for endsWithEmptyField(value[current[0]:current[1]]) {
			tail := foldTailPattern.FindStringIndex(value[current[1]:])
			if tail == nil {
				break
			}
			current[1] += tail[1]
		}
	}
	return merged
}

func endsWithEmptyField(match string) bool {
	last := match[strings.LastIndexAny(match, "\r\n")+1:]
	return emptyHeaderAtEnd.MatchString(last) || emptyMemberAtEnd.MatchString(last)
}

// unmaskedMembers returns the credential members to mask. The pattern finds a
// name and its quoted value, if any. A quoted value followed by text that is
// not a delimiter, and any other value, is masked through the end of the line,
// since its framing is not known. In diagnostics the indented lines after a
// member whose value is empty or not closed fold into it. A value that is already the mask is skipped, and
// the text after it is still searched, so masking a record twice leaves it as
// it was and a later member is never hidden behind an earlier one.
func (r *Redactor) unmaskedMembers(value string) [][]int {
	matches := memberPattern.FindAllStringSubmatchIndex(value, -1)
	mask := r.Mask()
	kept := matches[:0]
	covered := coveredRun{lineStart: -2}
	folded := r != nil && r.foldedHeaders
	for _, match := range matches {
		if match[0] < covered.end {
			if folded {
				if end := covered.reach(value, mask, match); end > covered.end {
					kept[len(kept)-1][1] = end
					covered.set(end)
				}
			}
			continue
		}
		if !memberToMask(value, mask, match, folded) {
			continue
		}
		kept = append(kept, match)
		covered.set(match[1])
	}
	return kept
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
func (c *coveredRun) reach(value, mask string, match []int) int {
	if c.lineStart == -2 {
		c.lineStart = strings.LastIndexAny(value[:c.end], "\r\n")
	}
	if match[0] < c.lineStart || c.tried[foldScheme] {
		return c.end
	}
	kind := coveredFold(value, match)
	if kind == foldNone || c.tried[kind] {
		return c.end
	}
	if !memberToMask(value, mask, match, true) {
		return c.end
	}
	c.tried[kind] = true
	return match[1]
}

// coveredFold classifies a member from its first bytes, without looking for
// the end of the line.
func coveredFold(value string, match []int) foldKind {
	if match[1] > match[3] {
		return closedValueFold(value, match)
	}
	start := match[3]
	if atLineEnd(value, start) || openQuotedValue(value[start:]) || emptyEscapedAt(value, start) {
		return foldScheme
	}
	return foldIndented
}

// closedValueFold classifies a member whose quoted value closes on the line.
func closedValueFold(value string, match []int) foldKind {
	next := match[1]
	for next < len(value) && (value[next] == ' ' || value[next] == '\t') {
		next++
	}
	switch {
	case next < len(value) && strings.IndexByte(",}]\r\n", value[next]) < 0:
		return foldIndented
	case atLineEnd(value, next) && emptyQuoted(value[match[3]:match[1]]):
		return foldScheme
	}
	return foldNone
}

func emptyQuoted(text string) bool {
	return text == `""` || text == "''"
}

func emptyEscapedAt(value string, start int) bool {
	rest, found := strings.CutPrefix(value[start:], escapedEmpty)
	if !found {
		return false
	}
	for len(rest) > 0 && (rest[0] == ' ' || rest[0] == '\t') {
		rest = rest[1:]
	}
	return rest == "" || rest[0] == '\r' || rest[0] == '\n'
}

// schemeMemberIn reports a member in text that is empty or not closed, whose
// next line may be a Basic or Bearer line.
func schemeMemberIn(text string) bool {
	for _, match := range memberPattern.FindAllStringSubmatchIndex(text, -1) {
		if coveredFold(text, match) == foldScheme {
			return true
		}
	}
	return false
}

// memberToMask sets the end of a member match, folding it in diagnostics when
// its value is not a closed string, and reports false for a value that is
// already the mask.
func memberToMask(value, mask string, match []int, folded bool) bool {
	quoted, framedEnd := match[1] > match[3], match[1]
	if !memberValueEnd(value, mask, match) {
		return false
	}
	closed := quoted && match[1] == framedEnd && !emptyMemberValue(value, match)
	if folded && !closed {
		foldMember(value, match)
	}
	return true
}

// escapedEmpty is an empty string value inside logged, escaped JSON.
const escapedEmpty = `\"\"`

// memberValueEnd sets the end of a member match and reports false when its
// value is already the mask.
func memberValueEnd(value, mask string, match []int) bool {
	if match[1] > match[3] {
		match[1] = memberEnd(value, match[1])
		return !maskedQuoted(value[match[3]:match[1]], mask)
	}
	if maskedBare(value[match[3]:], mask) {
		return false
	}
	match[1] = lineEnd(value, match[3])
	if rest, ok := strings.CutPrefix(
		value[match[3]:match[1]],
		escapedEmpty,
	); ok &&
		strings.Trim(rest, " \t") == "" {
		match[1] = match[3] + len(escapedEmpty)
	}
	return true
}

// foldMember extends a member whose value is empty or not closed, such as a
// bare or truncated one, over the indented lines that follow it. An empty
// member, or one whose quoted value is still open, also takes a Basic or
// Bearer line, as an empty header does.
func foldMember(value string, match []int) {
	end := match[1]
	for end < len(value) && (value[end] == ' ' || value[end] == '\t') {
		end++
	}
	if !atLineEnd(value, end) {
		return
	}
	tail := indentedFoldTail
	if emptyMemberValue(value, match) || openQuotedValue(value[match[3]:match[1]]) {
		tail = memberFoldTail
	}
	match[1] = end + tail.FindStringIndex(value[end:])[1]
}

// openQuotedValue reports a value that starts a quoted string and does not
// close it on the line, so the next line is inside the string.
func openQuotedValue(text string) bool {
	switch {
	case strings.HasPrefix(text, `\"`):
		return !closedEscapedValue(text)
	case strings.HasPrefix(text, "\"") || strings.HasPrefix(text, "'"):
		return !closedQuotePrefix.MatchString(text)
	}
	return false
}

// closedEscapedValue reports an escaped string, as in logged JSON, that closes
// on the line. A run of backslashes before a quote closes it when its length
// is 1 modulo 4 and is an embedded quote when it is 3 modulo 4.
func closedEscapedValue(text string) bool {
	for i := len(`\"`); i < len(text); {
		if text[i] == '\r' || text[i] == '\n' {
			return false
		}
		if text[i] != '\\' {
			i++
			continue
		}
		run := len(text[i:]) - len(strings.TrimLeft(text[i:], `\`))
		i += run
		if run%4 == 1 && i < len(text) && text[i] == '"' {
			return true
		}
	}
	return false
}

func emptyMemberValue(value string, match []int) bool {
	text := value[match[3]:match[1]]
	return text == "" || text == `""` || text == "''" || text == escapedEmpty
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
		nextMemberKey.MatchString(rest)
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

func mergeMatches(left, right [][]int) [][]int {
	if len(right) == 0 {
		return left
	}
	merged := make([][]int, 0, len(left)+len(right))
	for len(left) > 0 && len(right) > 0 {
		if left[0][3] <= right[0][3] {
			merged, left = append(merged, left[0]), left[1:]
		} else {
			merged, right = append(merged, right[0]), right[1:]
		}
	}
	return append(append(merged, left...), right...)
}

func (r *Redactor) redactText(value string) string {
	lengths := r.matchLengths(value, len(value))
	urls, headers := r.textPatterns(value)
	var result strings.Builder
	covered := 0
	for i := range len(value) {
		length := max(urls.lengthAt(i), headers.lengthAt(i))
		if i < len(lengths) {
			length = max(length, lengths[i])
		}
		if length > 0 {
			if i >= covered {
				result.WriteString(value[covered:i])
				result.WriteString(r.Mask())
			}
			covered = max(covered, i+length)
		}
	}
	if result.Len() != 0 {
		result.WriteString(value[covered:])
		value = result.String()
	}
	if r.matchesString(value) {
		return r.Mask()
	}
	return value
}
