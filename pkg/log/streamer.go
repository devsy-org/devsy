package log

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"strings"
	"sync"

	"github.com/devsy-org/devsy/internal/secretmask"
	"go.uber.org/zap/zapcore"
)

// StreamerOptions configures a JSON-aware subprocess log streamer.
type StreamerOptions struct {
	// Redactor is applied before subprocess lines are logged or retained.
	// When omitted, sensitive values from the current environment are masked.
	Redactor *secretmask.Redactor
	// FallbackLevel is used for non-structured subprocess output.
	FallbackLevel int
	// CaptureLines retains this many raw lines for ErrorOutput.
	CaptureLines int
	// CaptureBytes bounds the total raw bytes retained for ErrorOutput,
	// including newline separators. A zero value means no byte limit.
	CaptureBytes int
	// DetectLevelPrefixes preserves a level from timestamp-prefixed plain text.
	DetectLevelPrefixes bool
	// TreatUnknownJSONAsDebug preserves the historical tunnel behavior for
	// JSON messages whose level is absent or unrecognized.
	TreatUnknownJSONAsDebug bool
}

// JSONLogStreamer consumes line-oriented subprocess output. Devsy structured
// log envelopes are decoded and emitted at their original level; all other
// lines are emitted at FallbackLevel.
type JSONLogStreamer struct {
	pw   *io.PipeWriter
	done chan struct{}

	fallbackLevel           zapcore.Level
	detectLevelPrefixes     bool
	treatUnknownJSONAsDebug bool
	captureLines            int
	captureBytes            int
	redactor                *secretmask.Redactor
	masker                  fieldMasker

	mu            sync.Mutex
	lastLines     []string
	capturedBytes int
	closeOnce     sync.Once
	closeErr      error
}

// NewJSONLogStreamer returns a writer that decodes Devsy JSON log lines while
// preserving ordinary subprocess output at the configured fallback level.
func NewJSONLogStreamer(options StreamerOptions) *JSONLogStreamer {
	pr, pw := io.Pipe()
	streamer := &JSONLogStreamer{
		pw:                      pw,
		done:                    make(chan struct{}),
		fallbackLevel:           verbosityConstToZapLevel(options.FallbackLevel),
		detectLevelPrefixes:     options.DetectLevelPrefixes,
		treatUnknownJSONAsDebug: options.TreatUnknownJSONAsDebug,
		captureLines:            options.CaptureLines,
		captureBytes:            options.CaptureBytes,
		redactor:                options.Redactor,
	}
	streamer.redactor = secretmask.Combine(
		streamer.redactor,
		secretmask.NewEnvironmentRedactor(os.Environ()),
	)
	streamer.masker = newFieldMasker(streamer.redactor)
	if options.CaptureLines > 0 {
		streamer.lastLines = make([]string, 0, options.CaptureLines)
	}

	go streamer.process(pr)
	return streamer
}

func (s *JSONLogStreamer) Write(p []byte) (int, error) {
	return s.pw.Write(p)
}

// Close stops the reader after draining all complete and unterminated lines.
func (s *JSONLogStreamer) Close() error {
	if s.pw == nil {
		return nil
	}
	s.closeOnce.Do(func() { s.closeErr = s.pw.Close() })
	<-s.done
	return s.closeErr
}

// ErrorOutput returns the most recent captured raw lines, joined by newlines.
func (s *JSONLogStreamer) ErrorOutput() string {
	s.mu.Lock()
	defer s.mu.Unlock()

	return strings.Join(s.lastLines, "\n")
}

// LogLine processes one line. It is exported for callers that need to feed a
// line directly, while Write remains the normal subprocess boundary API.
func (s *JSONLogStreamer) LogLine(line string) {
	normalized := normalizeLine(line)
	if normalized == "" {
		return
	}
	if decoded, ok := s.decodeEnvelope(normalized); ok {
		logAtZapLevel(
			decoded.level,
			s.redactor.Redact(decoded.text),
			s.masker.keysAndValues(decoded.fields),
		)
		return
	}
	s.logPlainLine(normalizeLine(s.redactor.Redact(line)))
}

func normalizeLine(line string) string {
	return strings.ReplaceAll(strings.TrimSpace(line), "\r", "")
}

func (s *JSONLogStreamer) logPlainLine(line string) {
	level := s.fallbackLevel
	if detected, ok := s.routePrefix(line); ok {
		level = detected
	}
	logAtZapLevel(level, line, nil)
}

func (s *JSONLogStreamer) decodeEnvelope(line string) (decodedJSONLogLine, bool) {
	decoded, ok := decodeJSONLogLine([]byte(line))
	if !ok || (!decoded.recognized && !s.treatUnknownJSONAsDebug) {
		return decodedJSONLogLine{}, false
	}
	return decoded, true
}

func (s *JSONLogStreamer) routePrefix(line string) (zapcore.Level, bool) {
	if !s.detectLevelPrefixes {
		return 0, false
	}
	matched, level := extractLevelPrefix(line)
	return level, matched
}

func (s *JSONLogStreamer) process(reader io.Reader) {
	defer close(s.done)
	scanner := bufio.NewScanner(reader)
	buf := make([]byte, 0, 64*1024)
	scanner.Buffer(buf, 1024*1024)

	for scanner.Scan() {
		line := scanner.Text()
		s.LogLine(line)
		s.capture(s.masker.capturedLine(line))
	}
	if err := scanner.Err(); err != nil {
		Debugf("error reading subprocess output: %v", err)
	}
	if closer, ok := reader.(io.Closer); ok {
		_ = closer.Close()
	}
}

func (s *JSONLogStreamer) capture(line string) {
	if s.captureLines <= 0 && s.captureBytes <= 0 {
		return
	}
	if s.captureBytes > 0 && len(line) > s.captureBytes {
		line = line[len(line)-s.captureBytes:]
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for s.overCaptureLimit(len(line)) {
		s.dropOldestLine()
	}
	if s.byteOverflow(len(line)) {
		line = line[len(line)-(s.captureBytes-s.capturedBytes-1):]
	}
	if len(s.lastLines) > 0 {
		s.capturedBytes++
	}
	s.lastLines = append(s.lastLines, line)
	s.capturedBytes += len(line)
}

// overCaptureLimit reports whether the oldest line must go before a new line of
// size n can be captured.
func (s *JSONLogStreamer) overCaptureLimit(n int) bool {
	if s.captureLines > 0 && len(s.lastLines) >= s.captureLines {
		return true
	}
	return s.captureBytes > 0 && len(s.lastLines) > 0 && s.capturedBytes+1+n > s.captureBytes
}

// byteOverflow reports whether a new line of size n must be cut to fit the
// byte budget, after older lines were dropped.
func (s *JSONLogStreamer) byteOverflow(n int) bool {
	return s.captureBytes > 0 && len(s.lastLines) > 0 && s.capturedBytes+1+n > s.captureBytes
}

func (s *JSONLogStreamer) dropOldestLine() {
	if len(s.lastLines) == 0 {
		return
	}
	s.capturedBytes -= len(s.lastLines[0])
	if len(s.lastLines) > 1 {
		s.capturedBytes--
	}
	s.lastLines = s.lastLines[1:]
}

type jsonLine struct {
	Message string `json:"message,omitempty"`
	Msg     string `json:"msg,omitempty"`
	Level   string `json:"level,omitempty"`
	Error   any    `json:"error,omitempty"`
}

func (l *jsonLine) text() string {
	message := l.Message
	if message == "" {
		message = l.Msg
	}
	detail, ok := l.Error.(string)
	if message == "" || !ok || detail == "" || strings.Contains(message, detail) {
		return message
	}
	return message + ": " + detail
}

func PlainText(line string) string {
	if decoded, ok := decodeJSONLogLine([]byte(line)); ok {
		return decoded.text
	}
	return line
}

type decodedJSONLogLine struct {
	text       string
	level      zapcore.Level
	recognized bool
	fields     map[string]any
}

func decodeJSONLogLine(line []byte) (decodedJSONLogLine, bool) {
	var obj jsonLine
	if err := json.Unmarshal(line, &obj); err != nil || obj.text() == "" {
		return decodedJSONLogLine{}, false
	}
	level, recognized := normalizeZapLevel(obj.Level)
	return decodedJSONLogLine{
		text:       obj.text(),
		level:      level,
		recognized: recognized,
		fields:     extraFields(line, obj),
	}, true
}

const infoLevelName = "info"

func normalizeZapLevel(raw string) (zapcore.Level, bool) {
	switch strings.ToLower(raw) {
	case LevelTraceName, LevelDebugName:
		return zapcore.DebugLevel, true
	case infoLevelName:
		return zapcore.InfoLevel, true
	case "warning", "warn":
		return zapcore.WarnLevel, true
	case "error", "panic", "fatal":
		return zapcore.ErrorLevel, true
	default:
		return zapcore.DebugLevel, false
	}
}

func extractLevelPrefix(line string) (bool, zapcore.Level) {
	parts := strings.Fields(line)
	if len(parts) < 2 || !strings.Contains(parts[0], ":") {
		return false, 0
	}

	level, recognized := normalizeZapLevel(parts[1])
	if !recognized {
		return false, 0
	}
	return true, level
}

func logAtZapLevel(level zapcore.Level, message string, keysAndValues []any) {
	switch level {
	case zapcore.InfoLevel:
		Infow(message, keysAndValues...)
	case zapcore.WarnLevel:
		Warnw(message, keysAndValues...)
	case zapcore.ErrorLevel:
		Errorw(message, keysAndValues...)
	default:
		Debugw(message, keysAndValues...)
	}
}
