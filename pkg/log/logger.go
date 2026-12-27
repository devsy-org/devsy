package log

import (
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/devsy-org/devsy/internal/secretmask"
	"github.com/devsy-org/devsy/pkg/config"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"golang.org/x/term"
)

var (
	sugar atomic.Pointer[zap.SugaredLogger]
	// extraSinks fans every log line out to writers added by AddSink. The
	// stderr core remains the primary destination; sinks are additive.
	extraSinks = &writerFanout{}
	// atomicLevel backs both cores so SetLevel can change it after Init.
	atomicLevel = zap.NewAtomicLevel()
	jsonSinks   = &writerFanout{}
)

func init() {
	sugar.Store(zap.NewNop().Sugar())
}

// Config holds logger configuration parsed from CLI flags.
type Config struct {
	// Deprecated: use Level. Kept so provider repositories that still set it
	// compile until they move to Level and Format.
	Verbosity int
	// Deprecated: use Level.
	Quiet bool
	// Deprecated: use Level.
	Debug bool
	// Deprecated: use Level.
	VerbositySet bool

	Level        string // --log-level; empty falls back to DEVSY_LOG_LEVEL
	DefaultLevel string // persisted default when no explicit level is set
	Format       string // auto, text, plain, json or logfmt; empty falls back to DEVSY_LOG_FORMAT
	Redactor     *secretmask.Redactor
}

const (
	// FormatAuto picks text on a terminal and json otherwise.
	FormatAuto = "auto"

	formatText = "text"
	formatJSON = "json"
)

// InitProvider configures logging for a provider binary. Providers write to
// stderr for the host, so the defaults are info and json unless
// DEVSY_LOG_LEVEL or DEVSY_LOG_FORMAT say otherwise.
func InitProvider(providerName string) {
	level := os.Getenv(config.EnvLogLevel)
	if level == "" {
		level = LevelInfoName
	}
	format := os.Getenv(config.EnvLogFormat)
	if format == "" {
		format = formatJSON
	}
	Init(Config{Level: level, Format: format})
	sugar.Store(sugar.Load().Named(providerName))
}

// Init configures the global logger. Called once in root command PersistentPreRunE.
func Init(cfg Config) {
	cfg.Redactor = secretmask.Combine(cfg.Redactor, secretmask.NewEnvironmentRedactor(os.Environ()))
	if cfg.Level == "" {
		cfg.Level = os.Getenv(config.EnvLogLevel)
	}
	if cfg.Format == "" {
		cfg.Format = os.Getenv(config.EnvLogFormat)
	}
	atomicLevel.SetLevel(resolveLevel(cfg))
	encoder := resolveEncoder(cfg.Format)
	stderrWriter := zapcore.Lock(&redactingWriter{next: os.Stderr, redactor: cfg.Redactor})
	stderrCore := zapcore.NewCore(encoder, consoleWriter{next: stderrWriter}, atomicLevel)
	// A separate core writes to the fanout sink with the same level/encoder
	// so AddSink consumers see the same output stderr does.
	sinkCore := zapcore.NewCore(
		resolveEncoder(cfg.Format),
		&redactingWriter{next: extraSinks, redactor: cfg.Redactor},
		atomicLevel,
	)
	jsonCore := zapcore.NewCore(
		zapcore.NewJSONEncoder(jsonEncoderConfig()),
		&redactingWriter{next: jsonSinks, redactor: cfg.Redactor},
		atomicLevel,
	)
	core := zapcore.NewTee(stderrCore, sinkCore, jsonCore)

	logger := zap.New(core, zap.AddStacktrace(zapcore.FatalLevel))
	sugar.Store(logger.Sugar())
}

var consoleOutput = struct {
	sync.RWMutex
	suppressed int
}{}

type consoleWriter struct{ next zapcore.WriteSyncer }

func (w consoleWriter) Write(p []byte) (int, error) {
	consoleOutput.RLock()
	defer consoleOutput.RUnlock()
	if consoleOutput.suppressed > 0 {
		return len(p), nil
	}
	return w.next.Write(p)
}

func (w consoleWriter) Sync() error {
	consoleOutput.RLock()
	defer consoleOutput.RUnlock()
	if consoleOutput.suppressed > 0 {
		return nil
	}
	return w.next.Sync()
}

func SuppressConsoleOutput() func() {
	consoleOutput.Lock()
	consoleOutput.suppressed++
	consoleOutput.Unlock()
	var once sync.Once
	return func() { once.Do(func() { consoleOutput.Lock(); consoleOutput.suppressed--; consoleOutput.Unlock() }) }
}

type redactingWriter struct {
	mu       sync.Mutex
	next     io.Writer
	redactor *secretmask.Redactor
	stream   *secretmask.StreamingRedactor
}

func (w *redactingWriter) Write(p []byte) (int, error) {
	if w == nil || w.next == nil {
		return len(p), nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.stream == nil {
		w.stream = secretmask.NewStreamingRedactor(w.redactor)
	}
	redacted := []byte(w.stream.RedactChunk(string(p)))
	if len(redacted) == 0 {
		return len(p), nil
	}
	_, err := w.next.Write(redacted)
	if err != nil {
		return 0, err
	}
	return len(p), nil
}

func (w *redactingWriter) Sync() error {
	if w == nil || w.next == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.stream != nil {
		if pending := w.stream.Flush(); pending != "" {
			if _, err := w.next.Write([]byte(pending)); err != nil {
				return err
			}
		}
	}
	if syncer, ok := w.next.(interface{ Sync() error }); ok {
		return syncer.Sync()
	}
	return nil
}

// AddSink attaches w as an additional destination for log output for the
// duration of the returned remove func. Each line of log output is written to
// w in addition to stderr. Multiple concurrent sinks are supported.
//
// w must be safe for concurrent Write calls - AddSink does not serialize
// writes to a single sink. io.Pipe writers and io.MultiWriter wrapping
// pre-serialized destinations are both fine; bare bytes.Buffer is not.
func AddSink(w io.Writer) (remove func()) {
	return extraSinks.add(w)
}

func AddJSONSink(w io.Writer) (remove func()) {
	return jsonSinks.add(w)
}

// writerFanout is a zapcore.WriteSyncer that dispatches every Write to a
// dynamic set of writers. Safe for concurrent use.
type writerFanout struct {
	mu      sync.RWMutex
	writers []io.Writer
}

func (f *writerFanout) Write(p []byte) (int, error) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	for _, w := range f.writers {
		_, _ = w.Write(p)
	}
	return len(p), nil
}

func (*writerFanout) Sync() error { return nil }

func (f *writerFanout) add(w io.Writer) (remove func()) {
	f.mu.Lock()
	f.writers = append(f.writers, w)
	f.mu.Unlock()
	return func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		for i, x := range f.writers {
			if x == w {
				f.writers = append(f.writers[:i], f.writers[i+1:]...)
				return
			}
		}
	}
}

func resolveLevel(cfg Config) zapcore.Level {
	if level, ok := resolveExplicitLevel(cfg); ok {
		return level
	}
	return VerbosityToLevel(cfg.Verbosity)
}

// Precedence: deprecated Quiet > Debug > Verbosity > Level > persisted default.
// The deprecated fields only matter for provider binaries built against an older
// API, and they keep winning over Level as they did before.
func resolveExplicitLevel(cfg Config) (zapcore.Level, bool) {
	if cfg.Quiet {
		return zapcore.ErrorLevel, true
	}
	if cfg.Debug {
		return zapcore.DebugLevel, true
	}
	if cfg.VerbositySet || cfg.Verbosity > 0 {
		return VerbosityToLevel(cfg.Verbosity), true
	}
	return resolveConfiguredLevel(cfg.Level, cfg.DefaultLevel)
}

func resolveConfiguredLevel(explicit, fallback string) (zapcore.Level, bool) {
	if explicit != "" {
		return LevelFromString(explicit)
	}
	if fallback != "" {
		if level, ok := LevelFromString(fallback); ok {
			return level, true
		}
	}
	level, _ := LevelFromString(DefaultLevel)
	return level, true
}

// SetLevel changes the log level of the logger set up by Init. Commands that
// replace the root pre-run hook call it after flag parsing, because Init ran
// before the flags were parsed. An empty name keeps the current level.
func SetLevel(name string) error {
	if name == "" {
		return nil
	}
	parsed, ok := LevelFromString(name)
	if !ok {
		return fmt.Errorf("invalid log level %q, expected one of: %s",
			name, strings.Join(ValidLevels(), ", "))
	}
	atomicLevel.SetLevel(parsed)
	return nil
}

// resolveFormat maps auto to a concrete format and plain to its text alias.
func resolveFormat(format string) string {
	switch format {
	case FormatAuto, "":
		if term.IsTerminal(int(os.Stderr.Fd())) {
			return formatText
		}
		return formatJSON
	case "plain":
		return formatText
	default:
		return format
	}
}

func resolveEncoder(format string) zapcore.Encoder {
	switch resolveFormat(format) {
	case formatJSON:
		return zapcore.NewJSONEncoder(jsonEncoderConfig())
	case "logfmt":
		return newLogfmtEncoder()
	default:
		// "text" - use console encoder, with color if stderr is a terminal
		if colorEnabled() {
			return zapcore.NewConsoleEncoder(colorEncoderConfig())
		}
		return zapcore.NewConsoleEncoder(plainEncoderConfig())
	}
}

func colorEnabled() bool {
	if os.Getenv("NO_COLOR") != "" {
		return false
	}
	return term.IsTerminal(int(os.Stderr.Fd()))
}

func jsonEncoderConfig() zapcore.EncoderConfig {
	cfg := zap.NewProductionEncoderConfig()
	cfg.TimeKey = "ts"
	cfg.EncodeTime = zapcore.ISO8601TimeEncoder
	return cfg
}

func colorEncoderConfig() zapcore.EncoderConfig {
	cfg := zap.NewDevelopmentEncoderConfig()
	cfg.EncodeLevel = zapcore.CapitalColorLevelEncoder
	cfg.EncodeTime = zapcore.ISO8601TimeEncoder
	return cfg
}

func plainEncoderConfig() zapcore.EncoderConfig {
	cfg := zap.NewDevelopmentEncoderConfig()
	cfg.EncodeLevel = zapcore.CapitalLevelEncoder
	cfg.EncodeTime = zapcore.ISO8601TimeEncoder
	return cfg
}

// Underlying returns the raw *zap.Logger for advanced use cases.
func Underlying() *zap.Logger {
	return sugar.Load().Desugar()
}

// Sync flushes any buffered log entries. Call before process exit.
func Sync() error {
	return sugar.Load().Desugar().Sync()
}

// --- Package-level logging functions ---

func Debugf(format string, args ...any) { sugar.Load().Debugf(format, args...) }
func Infof(format string, args ...any)  { sugar.Load().Infof(format, args...) }
func Warnf(format string, args ...any)  { sugar.Load().Warnf(format, args...) }
func Errorf(format string, args ...any) { sugar.Load().Errorf(format, args...) }
func Fatalf(format string, args ...any) { sugar.Load().Fatalf(format, args...) }

func Debug(args ...any) { sugar.Load().Debug(args...) }
func Info(args ...any)  { sugar.Load().Info(args...) }
func Warn(args ...any)  { sugar.Load().Warn(args...) }
func Error(args ...any) { sugar.Load().Error(args...) }
func Fatal(args ...any) { sugar.Load().Fatal(args...) }

func Debugw(msg string, keysAndValues ...any) { sugar.Load().Debugw(msg, keysAndValues...) }
func Infow(msg string, keysAndValues ...any)  { sugar.Load().Infow(msg, keysAndValues...) }
func Warnw(msg string, keysAndValues ...any)  { sugar.Load().Warnw(msg, keysAndValues...) }
func Errorw(msg string, keysAndValues ...any) { sugar.Load().Errorw(msg, keysAndValues...) }
