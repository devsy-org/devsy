package redact

import (
	"bytes"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

func (r *Redactor) redactJSON(text string) (string, bool) {
	value, encoded, valid := r.sanitizeDocument(text, true)
	if valid && text != encoded && utf8.ValidString(text) && !r.ContainsValue(text) {
		decoder := json.NewDecoder(strings.NewReader(text))
		decoder.UseNumber()
		if sameJSONValue(decoder, value) {
			return text, true
		}
	}
	return encoded, valid
}

func sameJSONValue(decoder *json.Decoder, value any) bool {
	token, err := decoder.Token()
	if err != nil {
		return false
	}
	switch token {
	case json.Delim('{'):
		object, ok := value.(map[string]any)
		return ok && sameJSONObject(decoder, object)
	case json.Delim('['):
		array, ok := value.([]any)
		return ok && sameJSONArray(decoder, array)
	default:
		return token == value
	}
}

func sameJSONObject(decoder *json.Decoder, object map[string]any) bool {
	seen := make(map[string]bool, len(object))
	for decoder.More() {
		token, err := decoder.Token()
		key, ok := token.(string)
		if err != nil || !ok || seen[key] {
			return false
		}
		child, exists := object[key]
		if !exists || !sameJSONValue(decoder, child) {
			return false
		}
		seen[key] = true
	}
	return len(seen) == len(object) && closeJSONValue(decoder, '}')
}

func sameJSONArray(decoder *json.Decoder, array []any) bool {
	for _, child := range array {
		if !decoder.More() || !sameJSONValue(decoder, child) {
			return false
		}
	}
	return closeJSONValue(decoder, ']')
}

func closeJSONValue(decoder *json.Decoder, end json.Delim) bool {
	token, err := decoder.Token()
	return err == nil && token == end
}

// Limits on one SanitizeJSON call. Input over sanitizeJSONMax bytes, or with
// more than sanitizeJSONNodes values (counted as the commas, brackets and
// braces outside strings), more than sanitizeJSONMembers object members
// (counted as the colons outside strings) or nesting deeper than
// sanitizeJSONDepth, comes back before any decoding, each as its own fixed
// marker: the size cap first, then the limit the scan crosses first. Invalid
// JSON comes back as the mask.
//
// Measured allocations of the largest input each limit allows, in MiB, with no
// registered values and with 20,000, on Go 1.27.4 and Go 1.23.12 (the table is
// in doc.go): the worst in the table is 29.0 MiB (Go 1.27.4), and a sweep over
// masks found 37.9 MiB for a string with 20,000 values on Go 1.23.12.
// sanitizeJSONBytes bounds the shapes of the table at 64 MiB, and
// sanitizeJSONWorstBytes is the 150 MiB limit that a test of worst shapes
// checks; it is not a guarantee (see doc.go). sanitizeJSONFactor bounds the
// shapes of the test at the default mask only. sanitizeJSONRendered
// caps the rendered output, counted as json.Marshal writes it, and
// sanitizeJSONMaskMax the mask the cap accepts. With a 1 MiB cap and 32,768
// members the same shapes allocated 73 MiB and 136.5 MiB.
// SanitizeJSON is called once by Core and is not on the path of the slog
// handler.
const (
	sanitizeJSONMax     = 256 << 10
	sanitizeJSONNodes   = 1 << 16
	sanitizeJSONMembers = 1 << 14
	sanitizeJSONDepth   = 256
	sanitizeJSONFactor  = 200
	sanitizeJSONBytes   = 64 << 20
	// sanitizeJSONWorstBytes is the most one call of the four worst shapes
	// allocated in any single run on Go 1.23.12 (147.7 MiB) plus about 2%. The
	// test takes the median of five runs after a warm-up, which was 123.6 MiB
	// at most. The search is not exhaustive, so a call may exceed it.
	sanitizeJSONWorstBytes = 150 << 20
	// sanitizeJSONNestedBytes is the most a search over strings that hold
	// documents, nested one to four levels deep, and of the largest input
	// with masks of 63 to 65 bytes, found (292.7 MiB on Go 1.23.12, 201.3 MiB on
	// Go 1.27.4) plus 10%, rounded up. The searches are not exhaustive, so a
	// call may exceed it, and it is not a bound.
	sanitizeJSONNestedBytes = 322 << 20
	// sanitizeJSONRendered caps the rendered output of one call: the bytes
	// json.Marshal writes, masks and escapes included.
	sanitizeJSONRendered = 4 << 20
	// sanitizeJSONMaskMax is the longest mask the budget accepts. A call that
	// would write a longer one returns the output marker, so the cost of one
	// call does not grow with the length of an operator's mask.
	sanitizeJSONMaskMax = 64 << 10
	// sanitizeJSONDirectMask is the longest mask whose strings are redacted
	// without a check of the output size first.
	sanitizeJSONDirectMask = 64

	// sanitizeJSONOverSize replaces input over sanitizeJSONMax. It differs
	// from the mask so a reader can tell a withheld value from a masked one.
	sanitizeJSONOverSize = "[value withheld: over 256 KiB sanitize limit]"
	// sanitizeJSONOverRender replaces a document whose rendered output, with
	// the mask expanded, would pass sanitizeJSONRendered.
	sanitizeJSONOverRender = "[value withheld: output over 4 MiB sanitize limit]"
	// sanitizeJSONOverRenderJSON is the same marker as the text entry points
	// and the streams write it, so a withheld document leaves a visible value.
	sanitizeJSONOverRenderJSON = `"` + sanitizeJSONOverRender + `"`
	// The three document limits each have a marker built from the limit
	// alone, never from the input.
	sanitizeJSONOverNodes   = "[value withheld: over 65,536 values sanitize limit]"
	sanitizeJSONOverMembers = "[value withheld: over 16,384 members sanitize limit]"
	sanitizeJSONOverDepth   = "[value withheld: over 256 levels sanitize limit]"
)

// jsonBudget counts the values, the members and the depth of a document,
// skipping strings.
type jsonBudget struct {
	nodes, members, depth int
	inString, escaped     bool
}

// feed returns the marker of the limit that c crosses, or "". A byte that
// crosses both depth and values gives depth.
func (b *jsonBudget) feed(c byte) string {
	if b.inString || c == '"' {
		b.stringByte(c)
		return ""
	}
	b.structural(c)
	switch {
	case b.depth > sanitizeJSONDepth:
		return sanitizeJSONOverDepth
	case b.nodes > sanitizeJSONNodes:
		return sanitizeJSONOverNodes
	case b.members > sanitizeJSONMembers:
		return sanitizeJSONOverMembers
	}
	return ""
}

func (b *jsonBudget) stringByte(c byte) {
	switch {
	case b.escaped:
		b.escaped = false
	case c == '\\':
		b.escaped = true
	case c == '"':
		b.inString = !b.inString
	}
}

func (b *jsonBudget) structural(c byte) {
	switch c {
	case '[', '{':
		b.depth++
		b.nodes++
	case ']', '}':
		b.depth--
	case ',':
		b.nodes++
	case ':':
		b.members++
	}
}

// jsonBudgetMarker is the marker of the first limit data crosses, reading left
// to right, or "" when it is within all of them. It is one pass.
func jsonBudgetMarker(data []byte) string {
	var budget jsonBudget
	for _, c := range data {
		if marker := budget.feed(c); marker != "" {
			return marker
		}
	}
	return ""
}

func (r *Redactor) SanitizeJSON(data []byte) any {
	if len(data) > sanitizeJSONMax {
		return sanitizeJSONOverSize
	}
	if marker := jsonBudgetMarker(data); marker != "" {
		return marker
	}
	value, _, valid := r.sanitizeDocument(string(data), false)
	if !valid {
		value, _, _ = r.fallbackDocument(false)
	}
	return value
}

// fallbackDocument is what a whole-document fallback returns, through one
// mask-budget check for every path that gives up on the document.
func (r *Redactor) fallbackDocument(encode bool) (any, string, bool) {
	if len(r.Mask()) > sanitizeJSONMaskMax {
		return sanitizeJSONOverRender, sanitizeJSONOverRenderJSON, true
	}
	return r.Mask(), r.maskJSON(encode), true
}

// sanitizeDocument returns the sanitized value, its JSON text when encode is
// set, and whether text was JSON. A fixed value, such as the mask, is encoded
// only when the caller wants the text, so SanitizeJSON never copies a long
// mask into JSON it does not return.
func (r *Redactor) sanitizeDocument(text string, encode bool) (any, string, bool) {
	if !validJSONLine([]byte(text)) {
		return nil, "", false
	}
	s := &jsonSanitizer{r: r, left: sanitizeJSONRendered}
	preflight := s.left
	text = s.maskPEMStrings(text)
	if s.over() {
		return sanitizeJSONOverRender, sanitizeJSONOverRenderJSON, true
	}
	s.left = preflight
	value, ok := r.decodeSafe(text)
	if !ok {
		return r.fallbackDocument(encode)
	}
	value = s.value(value)
	if s.over() {
		return sanitizeJSONOverRender, sanitizeJSONOverRenderJSON, true
	}
	result, err := json.Marshal(value)
	if err != nil || r.ContainsValue(string(result)) ||
		r.unsafeUnescapedJSON(value, string(result), r.ContainsValue) {
		return r.fallbackDocument(encode)
	}
	return value, string(result), true
}

func (r *Redactor) unsafeUnescapedJSON(value any, encoded string, matches func(string) bool) bool {
	if r == nil || r.matcher == nil || !strings.Contains(encoded, `\u00`) {
		return false
	}
	var rendered bytes.Buffer
	encoder := json.NewEncoder(&rendered)
	encoder.SetEscapeHTML(false)
	return encoder.Encode(value) != nil || matches(strings.TrimSuffix(rendered.String(), "\n"))
}

func (r *Redactor) maskJSON(encode bool) string {
	if !encode {
		return ""
	}
	return r.jsonMask()
}

func (r *Redactor) jsonMask() string {
	encoded, _ := json.Marshal(r.Mask())
	return string(encoded)
}

// decodeSafe decodes text and reports false when a registered value would
// cross its tokens or hide in an escape.
func (r *Redactor) decodeSafe(text string) (any, bool) {
	if r.literalCrossesJSONValues(text) {
		return nil, false
	}
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.UseNumber()
	var value any
	if decoder.Decode(&value) != nil {
		return nil, false
	}
	return value, !r.unsafeUnescapedJSON(value, text, r.literalCrossesJSONValues)
}

// jsonSanitizer holds what is left of the output budget of one SanitizeJSON
// call. Every mask, string and number it produces is charged, so a long mask
// cannot grow the rendered document past sanitizeJSONRendered.
type jsonSanitizer struct {
	r    *Redactor
	left int
	// maskLen is the encoded length of the mask, or 0 before it is known.
	maskLen int
	// reuse is the output of the probe redaction of the string last checked,
	// when no mask was written in it: the real mask would not change it, so
	// the string is not redacted a second time.
	reuse    string
	hasReuse bool
}

// maskCost is the bytes one mask takes in the output, quotes included. It is
// measured without encoding the mask.
func (s *jsonSanitizer) maskCost() int {
	if s.maskLen == 0 {
		s.maskLen = sanitizeJSONRendered + 1
		if mask := s.r.Mask(); len(mask) <= sanitizeJSONMaskMax {
			s.maskLen = jsonStringLen(mask)
		}
	}
	return s.maskLen
}

// charge takes n bytes of the budget and reports whether any is left.
func (s *jsonSanitizer) charge(n int) bool {
	s.left -= n
	return !s.over()
}

// jsonStringLen is the length of s as json.Marshal writes it, quotes included:
// the characters < > & U+2028 U+2029 and control bytes take six bytes, an
// invalid byte takes six for \ufffd, a quote, a backslash and the short
// escapes take two.
func jsonStringLen(s string) int {
	n := 2
	for i := 0; i < len(s); {
		c := s[i]
		if c < utf8.RuneSelf {
			n += asciiJSONLen(c)
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == utf8.RuneError && size == 1, r == '\u2028', r == '\u2029':
			n += 6
		default:
			n += size
		}
		i += size
	}
	return n
}

func asciiJSONLen(c byte) int {
	switch c {
	case '"', '\\', '\b', '\f', '\n', '\r', '\t':
		return 2
	case '<', '>', '&':
		return 6
	}
	if c < 0x20 {
		return 6
	}
	return 1
}

func (s *jsonSanitizer) over() bool { return s.left < 0 }

func (s *jsonSanitizer) mask() string {
	s.left -= s.maskCost()
	return s.r.Mask()
}

func (s *jsonSanitizer) value(value any) any {
	if s.over() {
		return nil
	}
	switch value := value.(type) {
	case string:
		return s.str(value)
	case json.Number, bool, nil:
		return s.scalar(value)
	case []any:
		return s.array(value)
	case map[string]any:
		return s.object(value)
	default:
		return s.mask()
	}
}

// fits reports that Redact of value, with the real mask, stays in the budget.
// It redacts with a probe mask absent from value, so the long mask is never
// built. Every mask written holds the probe, so an output without it has no
// mask, and that is the one redaction most strings take. An output with it may
// hold probe bytes that a normalized document, not a mask, wrote; a second
// redaction with a probe one byte longer then counts the masks as the
// difference of the lengths, without reading the output.
func (s *jsonSanitizer) fits(value string) bool {
	if worst := 6*len(value) + (len(value)+1)*s.maskCost(); worst <= s.left && !s.maskEscapes() {
		return true
	}
	probeMask := absentProbe(value, s.r.probeAlphabet())
	if probeMask == "" {
		return s.fitsCounted(value)
	}
	redact := func(mask string) string { return s.redactWithMask(value, mask) }
	short := redact(probeMask)
	masks := 0
	if strings.Contains(short, probeMask) {
		masks = len(redact(probeMask+probeMask[:1])) - len(short)
	}
	if masks == 0 {
		s.reuse, s.hasReuse = short, true
		return jsonStringLen(short) <= s.left
	}
	extra := s.maskExtra(masks, probeMask, short, redact)
	return jsonStringLen(short)+masks*extra <= s.left
}

func (s *jsonSanitizer) redactWithMask(value, mask string) string {
	var probe Redactor
	if s.r != nil {
		probe = *s.r
	}
	probe.mask, probe.probe = mask, true
	return probe.Redact(value)
}

func (s *jsonSanitizer) scalar(value any) any {
	rendered := "null"
	switch value := value.(type) {
	case json.Number:
		rendered = value.String()
	case bool:
		rendered = strconv.FormatBool(value)
	}
	if s.r.ContainsValue(rendered) {
		return s.mask()
	}
	s.left -= len(rendered)
	return value
}

func (r *Redactor) sanitizeString(value string) string {
	if len(value) <= maxOneShotBytes && r.matchesString(value) {
		return r.Mask()
	}
	return r.Redact(value)
}

func (r *Redactor) matchesString(value string) bool {
	if r == nil || r.matcher == nil {
		return false
	}
	if r.ContainsValue(value) {
		return true
	}
	if !needsEscaping(value) {
		return false
	}
	if r.ContainsValue(strconv.Quote(value)) {
		return true
	}
	encoded, _ := json.Marshal(value)
	return r.ContainsValue(string(encoded))
}

// needsEscaping reports bytes that Go or JSON quoting rewrites. Without
// them the quoted forms hold the same bytes as the text, already checked.
func needsEscaping(value string) bool {
	if strings.ContainsAny(value, "\"\\<>&") {
		return true
	}
	for i := range len(value) {
		if value[i] < 0x20 || value[i] >= 0x7f {
			return true
		}
	}
	return false
}

func (r *Redactor) literalCrossesJSONValues(text string) bool {
	lengths := r.matchLengths(text, len(text))
	if len(lengths) == 0 {
		return false
	}
	index, crossed := nextMatch(lengths, 0), false
	walkJSONTokens(text, func(start, end int) bool {
		if index >= len(lengths) {
			return false
		}
		if index >= end {
			return true
		}
		if !r.masksToken(text[start:end]) {
			crossed = true
			return false
		}
		if index = matchesWithinToken(lengths, index, start, end); index < 0 {
			crossed = true
		}
		return !crossed
	})
	return crossed
}

func (r *Redactor) masksToken(token string) bool {
	switch token[0] {
	case '{', '}', '[', ']':
		return false
	case '"':
		return r.matchesString(jsonTokenString(token))
	default:
		return true
	}
}

func matchesWithinToken(lengths []int, index, start, end int) int {
	for index < end && index < len(lengths) {
		if index < start || index+lengths[index] > end {
			return -1
		}
		index = nextMatch(lengths, index+1)
	}
	return index
}

func nextMatch(lengths []int, index int) int {
	for index < len(lengths) && lengths[index] == 0 {
		index++
	}
	return index
}

func (s *jsonSanitizer) array(values []any) []any {
	s.left -= 2 + max(0, len(values)-1)
	if s.over() {
		return nil
	}
	result := make([]any, len(values))
	for i, value := range values {
		result[i] = s.value(value)
	}
	return result
}

// objectKeys holds the keys of one object as the output shows them. reserved
// holds every shown key, so an alias never lands on one.
type objectKeys struct {
	sorted   []string
	display  map[string]string
	reserved map[string]bool
	// lastAlias is built at the first alias, so most objects never allocate it.
	lastAlias map[string]int
}

// cleanKeys redacts the keys and stops as soon as the budget is spent.
// The caller makes the slice and the maps, so that small ones stay on its
// stack.
func (s *jsonSanitizer) cleanKeys(
	values map[string]any, sorted []string, display map[string]string, reserved map[string]bool,
) ([]string, bool) {
	for key := range values {
		sorted = append(sorted, key)
		cleaned := s.str(key)
		if s.over() {
			return sorted, false
		}
		display[key] = cleaned
		reserved[cleaned] = true
	}
	slices.Sort(sorted)
	return sorted, true
}

// shownKey is the key the output shows for key: its cleaned form, or an alias
// when another member already shows that form. When the object cannot go on,
// halt is set and result is what the object becomes: nil when the budget is
// spent, the mask when an alias holds a registered value.
func (s *jsonSanitizer) shownKey(
	keys *objectKeys, output map[string]any, key string,
) (shown string, halt bool, result any) {
	cleaned := keys.display[key]
	if _, exists := output[cleaned]; !exists {
		return cleaned, false, nil
	}
	if keys.lastAlias == nil {
		keys.lastAlias = make(map[string]int)
	}
	alias, ok := unusedKeyWithin(cleaned, keys.reserved, keys.lastAlias, s.charge)
	switch {
	case !ok:
		return "", true, nil
	case s.r.matchesString(alias):
		return "", true, s.mask()
	}
	return alias, false, nil
}

func (s *jsonSanitizer) object(values map[string]any) any {
	s.left -= 2 + max(0, len(values)-1) + len(values)
	if s.over() {
		return nil
	}
	display := make(map[string]string, len(values))
	reserved := make(map[string]bool, len(values))
	sorted, ok := s.cleanKeys(values, make([]string, 0, len(values)), display, reserved)
	if !ok {
		return nil
	}
	keys := objectKeys{sorted: sorted, display: display, reserved: reserved}
	output := make(map[string]any, len(values))
	for _, key := range keys.sorted {
		if s.over() {
			return nil
		}
		cleaned, halt, result := s.shownKey(&keys, output, key)
		if halt {
			return result
		}
		if IsCredentialKey(key) {
			output[cleaned] = s.mask()
		} else {
			output[cleaned] = s.value(values[key])
		}
	}
	return output
}
