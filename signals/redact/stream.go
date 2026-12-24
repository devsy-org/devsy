package redact

import (
	"errors"
	"strings"
	"sync"
)

// streamLineLimit bounds one record, which may span several lines.
const streamLineLimit = 64 * 1024

// chunkStream redacts text that arrives in chunks of any size and gives the
// same output however the input is split. It is internal: nothing exported
// reaches it. A record is a line or a bracket-led JSON value, held up to
// 64 KiB, and a longer one is masked whole. It writes the default mask only
// and takes built-in rules only.
//
// The member masker reads the input first, and the record rules read what it
// wrote. That order keeps a record rule from hiding a key or the opening
// bracket of a value from the member masker, but it lets the member masker
// hide text from the record rules: a one-line private key block loses its
// BEGIN line, and the 64 KiB limit is counted after the member masker shortens
// a value. Both are open until the stages read the original bytes.
// Only the diagnostic mode follows folded headers. Overlong plain lines
// still differ from one-shot Redact.
type chunkStream struct {
	mu        sync.Mutex
	base      *Redactor
	line      []byte
	lineStart int64
	offset    int64
	search    matchScan
	records   []streamRecord
	// head is the first record not yet written. Records before it are spent;
	// they are dropped in one copy when they are half the slice, so the work
	// per record stays constant on average.
	head int
	// moved counts the records that compaction copied, for the cost test.
	moved       int
	secrets     []byteSpan
	tracker     recordTracker
	lineTracker recordTracker
	recovering  bool
	recordStart int64
	held        []byte
	heldEnd     byte
	heldCRLF    bool
	heldPEM     pemLine
	fold        headerFold
	members     memberMasker
	pem         pemStreamState
	pemRoll     *pemLongLine
}

type streamRecord struct {
	data       []byte
	start, end int64
	delimiter  byte
	crlf       bool
	bad        bool
	pem        pemLine
	pemCap     bool
}

type byteSpan struct {
	start, end int64
	width      int64
}

// errStreamValues is returned by newCheckedStream for a Redactor that holds
// registered values or environment values. A registered value can match text
// that the member masker replaces first, so the matcher never sees it, and one
// that equals a credential name changes what the member masker reads.
var errStreamValues = errors.New("redact: a chunk stream does not take registered values yet")

// newCheckedStream returns a chunkStream with the built-in rules of the
// Redactor. It fails closed with errStreamValues when the Redactor holds
// registered values. A nil Redactor stands for the defaults.
func newCheckedStream(redactor *Redactor) (*chunkStream, error) {
	if redactor != nil && len(redactor.values) > 0 {
		return nil, errStreamValues
	}
	return openStream(redactor), nil
}

// openStream builds a chunkStream without the restriction on registered
// values, for the tests of the cross-record rules.
func openStream(redactor *Redactor) *chunkStream {
	if redactor == nil {
		redactor = &Redactor{}
	}
	return &chunkStream{base: redactor.streamSafe()}
}

func newDiagnosticStream(redactor *Redactor) (*chunkStream, error) {
	stream, err := newCheckedStream(redactor)
	if err != nil {
		return nil, err
	}
	stream.base.foldedHeaders = true
	return stream, nil
}

func (s *chunkStream) RedactChunk(chunk string) string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureBase()

	var output strings.Builder
	s.members.mask = s.base.jsonMask()
	size := diagnosticBatchSize(len(chunk), s.base.foldedHeaders)
	for len(chunk) > size {
		s.feed(s.members.write(chunk[:size]), &output)
		chunk = chunk[size:]
	}
	s.feed(s.members.write(chunk), &output)
	return output.String()
}

func (s *chunkStream) Flush() string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureBase()

	var output strings.Builder
	s.feed(s.members.flush(), &output)
	if s.offset > s.recordStart {
		s.finishLine(0)
	}
	s.drain(&output, s.offset)
	output.WriteString(s.pem.flushMarker(s.base.Mask()))
	s.search = matchScan{}
	s.offset, s.lineStart, s.recordStart = 0, 0, 0
	s.secrets = nil
	s.pem = pemStreamState{}
	s.fold = headerFold{}
	return output.String()
}

func (s *chunkStream) feed(chunk string, output *strings.Builder) {
	for chunk != "" {
		i := strings.IndexAny(chunk, "\r\n")
		if i < 0 {
			s.ingest(chunk, 0)
			break
		}
		s.ingest(chunk[:i], chunk[i])
		chunk = chunk[i+1:]
		s.drain(output, s.safeOffset())
	}
	s.drain(output, s.safeOffset())
}

// ensureBase makes a zero chunkStream fail closed under the default rules.
func (s *chunkStream) ensureBase() {
	if s.base == nil {
		s.base = &Redactor{}
	}
}

func (s *chunkStream) ingest(text string, delimiter byte) {
	if s.offset == s.lineStart {
		s.pem.startLine(text, delimiter)
	}
	s.buffer(text)
	s.scan(text)
	s.trackLine(text)
	if delimiter != 0 {
		s.scanDelimiter(delimiter)
		if !s.pem.open {
			s.track(delimiter)
		}
		s.finishLine(delimiter)
	}
}

func (s *chunkStream) trackLine(text string) {
	if s.pem.open {
		return
	}
	if s.base.foldedHeaders && s.pemRoll != nil && !s.recovering && s.tracker.skipPlain(text) {
		return
	}
	s.trackText(text)
}

func (s *chunkStream) trackText(text string) {
	for i := range len(text) {
		s.track(text[i])
	}
}

// Keep the current line separate until the tracker commits to the record.
func (s *chunkStream) buffer(text string) {
	switch {
	case s.pemRoll != nil:
		s.feedLongLine(text)
	case int64(len(text)) > streamLineLimit-(s.offset-s.lineStart):
		s.pemRoll = s.pem.rollLongLine()
		s.feedLongLine(string(s.line))
		s.feedLongLine(text)
		s.line = nil
	default:
		s.line = append(s.line, text...)
	}
}

func (s *chunkStream) feedLongLine(text string) {
	tail := s.pemRoll.feed(text)
	if s.pem.open {
		s.trackText(tail)
	}
}

func (s *chunkStream) track(c byte) {
	rejected := s.tracker.feed(c)
	if !s.recovering {
		if rejected {
			s.tracker.retry(c)
		}
		return
	}
	if s.lineTracker.feed(c) {
		s.lineTracker.retry(c)
	}
	if rejected {
		s.releaseHeld()
		s.tracker, s.lineTracker = s.lineTracker, s.tracker
	}
	if rejected || !s.tracker.open() || s.tracker.bad {
		s.recovering = false
		s.lineTracker.reset()
	}
}

// Recover at the physical line boundary without storing a replay copy or
// rescanning an overlong line.
func (s *chunkStream) releaseHeld() {
	record := streamRecord{
		start: s.recordStart, end: s.lineStart, delimiter: s.heldEnd, crlf: s.heldCRLF,
		pem: s.heldPEM, pemCap: s.pem.takeCapMarker(),
	}
	record.setData(s.held)
	s.records = append(s.records, record)
	s.recordStart, s.held, s.heldEnd, s.heldCRLF = s.lineStart, nil, 0, false
	s.heldPEM = pemLine{}
}

func (s *chunkStream) scan(text string) {
	if s.base.matcher == nil {
		s.offset += int64(len(text))
		return
	}
	for i := range len(text) {
		s.scanByte(text[i], false)
	}
}

func (s *chunkStream) scanDelimiter(delimiter byte) {
	if s.base.matcher == nil {
		s.offset++
		return
	}
	s.scanByte(delimiter, true)
}

func (s *chunkStream) scanByte(value byte, delimiter bool) {
	matcher := s.base.matcher
	if !s.search.started {
		s.search = matcher.start()
	}
	s.search = matcher.advance(s.search, value)
	s.offset++
	longest := int64(s.search.longest())
	start := s.offset - longest
	if longest > 0 && (delimiter || start < s.lineStart) {
		s.addSecret(byteSpan{start: start, end: s.offset})
	}
}

func (s *chunkStream) addSecret(span byteSpan) {
	n := len(s.secrets)
	// Matches in one open record may mask it once, even across blank
	// lines. Keep earlier records' spans for cross-record matching.
	if n != 0 && s.secrets[n-1].end > s.recordStart && s.secrets[n-1].end <= span.start {
		span.start = s.secrets[n-1].start
		s.secrets = s.secrets[:n-1]
	}
	s.secrets = appendSpan(s.secrets, span)
}

func appendSpan(spans []byteSpan, span byteSpan) []byteSpan {
	for len(spans) != 0 {
		previous := spans[len(spans)-1]
		if previous.end <= span.start {
			break
		}
		if previous.start < span.start {
			span.start = previous.start
			span.width = previous.width
		} else if previous.start == span.start {
			span.width = max(previous.width, span.width)
		}
		spans = spans[:len(spans)-1]
	}
	return append(spans, span)
}

func (s *chunkStream) finishLine(delimiter byte) {
	pem := s.pem.finish(s.line, s.offset-s.lineStart, delimiter, s.pemRoll)
	s.pemRoll = nil
	tail := s.trackEndTail(pem, delimiter)
	if delimiter != 0 && (pem.role == pemOrdinary || tail) && s.tracker.open() {
		if tail {
			s.heldPEM = pem
		}
		s.continueRecord(delimiter)
	} else {
		s.closeRecord(delimiter, pem)
	}
	s.lineStart = s.offset
}

// Only a confirmed raw END with no new open block can start a tail record.
func (s *chunkStream) trackEndTail(pem pemLine, delimiter byte) bool {
	if pem.end == 0 || s.pem.open {
		return false
	}
	if pem.role == pemEndLineRole {
		s.trackText(string(s.line[pem.end:]))
	}
	if delimiter != 0 {
		s.track(delimiter)
	}
	return true
}

func (s *chunkStream) continueRecord(delimiter byte) {
	s.heldCRLF = delimiter == '\n' && s.heldEnd == '\r' && s.offset-s.lineStart == 1
	if s.canHoldLine() {
		s.held = append(s.held, s.line...)
		s.held = append(s.held, delimiter)
	} else {
		s.held = nil
	}
	s.line = nil
	s.heldEnd = delimiter
	s.tracker.continued = true
	s.recovering = !s.tracker.bad
	s.lineTracker.reset()
}

func (s *chunkStream) canHoldLine() bool {
	// The offset includes the just-read terminator, which is not in line yet.
	length := s.offset - s.recordStart
	return length <= streamLineLimit+2 && int64(len(s.held)+len(s.line)) == length-1
}

func (s *chunkStream) closeRecord(delimiter byte, pem pemLine) {
	record := streamRecord{
		start: s.recordStart, end: s.offset,
		delimiter: delimiter, bad: s.tracker.finish(),
		pem: s.recordPEM(pem), pemCap: s.pem.takeCapMarker(),
	}
	if pem.role == pemBeginLineRole && s.recordStart != s.lineStart {
		record.pem.role = pemBodyLine
	}
	if record.contentLength() <= streamLineLimit {
		record.data = s.line
		if len(s.held) != 0 {
			s.held = append(s.held, s.line...)
			record.data = s.held
		}
	}
	s.records = append(s.records, record)
	s.line, s.held, s.heldEnd, s.heldCRLF = nil, nil, 0, false
	s.heldPEM = pemLine{}
	s.recovering = false
	s.lineTracker.reset()
	s.recordStart = s.offset
}

func (s *chunkStream) recordPEM(pem pemLine) pemLine {
	if s.heldPEM.role == pemOrdinary {
		return pem
	}
	if pem.role == pemOrdinary {
		return s.heldPEM
	}
	return pemLine{role: pemBodyLine}
}

func (s *chunkStream) safeOffset() int64 {
	if !s.search.started {
		return s.offset
	}
	return s.offset - int64(s.search.proper())
}

func (s *chunkStream) drain(output *strings.Builder, limit int64) {
	for s.head < len(s.records) && s.records[s.head].end <= limit {
		s.writeRecord(output, s.records[s.head])
		s.records[s.head] = streamRecord{}
		s.head++
	}
	s.compactRecords()
	for len(s.secrets) > 0 && s.secrets[0].end <= s.recordStart && s.head == len(s.records) {
		s.secrets = s.secrets[1:]
	}
}

// compactRecords drops the spent records once they are half the slice, so the
// slice holds at most twice the pending records and each copy moves no more
// records than were spent since the last one. Nothing pending drops them all
// without a move.
func (s *chunkStream) compactRecords() {
	if s.head*2 < len(s.records) {
		return
	}
	kept := copy(s.records, s.records[s.head:])
	s.moved += kept
	clear(s.records[kept:])
	s.records, s.head = s.records[:kept], 0
}

func (s *chunkStream) writeRecord(output *strings.Builder, record streamRecord) {
	for len(s.secrets) > 0 && s.secrets[0].end <= record.start {
		s.secrets = s.secrets[1:]
	}
	if record.pemCap {
		output.WriteString(s.base.Mask() + pemCapTag + "\n")
	}
	output.WriteString(s.pemRecordText(record))
	if record.crlf {
		output.WriteByte('\r')
	}
	if record.delimiter != 0 {
		output.WriteByte(record.delimiter)
	}
}

func (s *chunkStream) pemRecordText(record streamRecord) string {
	folded := s.base.foldedHeaders &&
		s.fold.advance(record.data, record.delimiter, record.contentLength())
	switch record.pem.role {
	case pemBodyLine:
		return s.base.Mask()
	case pemEndLineRole, pemBeginLineRole:
		return s.pemBoundaryText(record, folded)
	case pemLFTail:
		return ""
	case pemOrdinary:
	}
	return s.streamRecordText(record, folded)
}

func (s *chunkStream) pemBoundaryText(record streamRecord, folded bool) string {
	if record.pem.role == pemEndLineRole {
		if folded {
			return s.base.Mask()
		}
		return s.pemEndText(record)
	}
	if record.contentLength() > streamLineLimit || record.bad {
		return s.base.Mask()
	}
	return s.streamRecordText(record, folded)
}

func (s *chunkStream) streamRecordText(record streamRecord, folded bool) string {
	if folded {
		return s.foldedRecordText(record)
	}
	return s.recordText(record)
}

func (s *chunkStream) foldedRecordText(record streamRecord) string {
	if record.bad || validJSONLine(record.data) ||
		len(s.secrets) > 0 && s.secrets[0].start < record.end {
		return s.base.jsonMask()
	}
	return s.base.Mask()
}

func (s *chunkStream) pemEndText(record streamRecord) string {
	if record.pem.end > len(record.data) {
		return s.base.Mask()
	}
	text := string(record.data)
	record.data = record.data[record.pem.end:]
	record.start += int64(record.pem.end)
	tail := s.recordText(record)
	mask := s.base.Mask()
	if tail == "" || badPEMEndRecord(text) {
		return mask
	}
	// Dropping the prefix can hide an ordinary rule that would mask the tail.
	if !strings.HasSuffix(s.base.Redact(text), tail) && s.lineNeedsMask(text, s.base.jsonMask()) {
		return mask
	}
	return mask + tail
}

func badPEMEndRecord(text string) bool {
	var tracker recordTracker
	for i := range len(text) {
		if tracker.feed(text[i]) {
			tracker.retry(text[i])
		}
	}
	return tracker.finish()
}

func (s *chunkStream) recordText(record streamRecord) string {
	switch {
	case record.contentLength() == 0:
		return ""
	case record.contentLength() > streamLineLimit, record.bad:
		return s.base.jsonMask()
	case len(s.secrets) > 0 && s.secrets[0].start < record.end:
		return s.base.jsonMask()
	default:
		return s.redactRecord(string(record.data))
	}
}

func (s *chunkStream) redactRecord(text string) string {
	if strings.ContainsAny(text, "\r\n") && s.physicalLineMasks(text) {
		return s.base.jsonMask()
	}
	return s.base.Redact(text)
}

// Grouped JSON reads strings separately. Preserve the physical-line rules
// by masking the group when a line still needs a mask.
func (s *chunkStream) physicalLineMasks(text string) bool {
	jsonMask := s.base.jsonMask()
	for {
		cut := strings.IndexAny(text, "\r\n")
		line := text
		if cut >= 0 {
			line = text[:cut]
		}
		if s.lineNeedsMask(line, jsonMask) {
			return true
		}
		if cut < 0 {
			return false
		}
		text = text[cut+1:]
	}
}

func (s *chunkStream) lineNeedsMask(line, jsonMask string) bool {
	masked := s.base.Redact(line)
	if masked == line || strings.ReplaceAll(masked, jsonMask, defaultMask) ==
		strings.ReplaceAll(line, jsonMask, defaultMask) {
		return false
	}
	// A mask changes when its spelling changes. JSON normalization does not.
	probe := *s.base
	probe.mask = "###"
	return probe.Redact(line) != masked
}

func (r streamRecord) contentLength() int64 {
	length := r.end - r.start
	if r.delimiter != 0 {
		length--
	}
	if r.crlf {
		length--
	}
	return length
}

func (r *streamRecord) setData(data []byte) {
	length := r.contentLength()
	switch {
	case length > streamLineLimit:
		return
	case length > int64(len(data)):
		r.bad = true
	default:
		r.data = data[:length]
	}
}
