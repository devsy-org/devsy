// Package subprocess provides bounded, redacted subprocess diagnostics.
package subprocess

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/devsy-org/devsy/internal/secretmask"
	"github.com/devsy-org/devsy/internal/status"
)

const (
	// MaxCapturedLines and MaxCapturedBytes bound each captured stream.
	MaxCapturedLines = 200
	MaxCapturedBytes = 1 << 20
)

// Options configures a command invocation.
type Options struct {
	Dir   string
	Env   []string
	Stdin io.Reader
	// Stdout optionally receives complete, unredacted stdout for a protocol
	// consumer. It must not be a diagnostic log sink. Result capture remains
	// bounded and redacted independently.
	Stdout io.Writer
	// Diagnostic optionally receives redacted copies of each stream for
	// retained history. Its writers are best effort: errors are ignored and
	// never change the command result. Unlike Stdout it may be a log sink.
	Diagnostic DiagnosticSink
	Redactor   *secretmask.Redactor
	// SensitiveValues contains secret values that may appear in argv or in
	// subprocess output but are not represented by a sensitive environment
	// variable. Values are masked before capture and command rendering.
	SensitiveValues []string
	// OperationID links diagnostics to the semantic operation that spawned
	// the command. When empty, Run derives it from ctx.
	OperationID string
	OnStart     func(pid int)
}

// DiagnosticSink holds optional per-stream destinations for redacted output.
type DiagnosticSink struct {
	Stdout io.Writer
	Stderr io.Writer
}

// streams carries the optional destinations of one command run.
type streams struct {
	stdout     io.Writer
	diagnostic DiagnosticSink
	onStart    func(pid int)
}

// bestEffortWriter drops write errors so a failing sink cannot fail the
// command that produced the output.
type bestEffortWriter struct{ next io.Writer }

func (w bestEffortWriter) Write(p []byte) (int, error) {
	_, _ = w.next.Write(p)
	return len(p), nil
}

// diagnosticWriter wraps sink so it receives redacted text and reports its
// final suffix on flush. It returns nil when there is no sink.
func diagnosticWriter(sink io.Writer, redactor *secretmask.Redactor) *StreamingRedactingWriter {
	if sink == nil {
		return nil
	}
	return &StreamingRedactingWriter{Next: bestEffortWriter{next: sink}, Redactor: redactor}
}

// RedactingWriter forwards output after applying redaction. It is useful when
// a subprocess must stream diagnostics while retaining the same safety policy
// as captured output.
type RedactingWriter struct {
	Next     io.Writer
	Redactor *secretmask.Redactor
}

func (w RedactingWriter) Write(p []byte) (int, error) {
	if w.Next == nil {
		return len(p), nil
	}
	if w.Redactor == nil {
		return w.Next.Write(p)
	}
	redacted := []byte(w.Redactor.Redact(string(p)))
	n, err := w.Next.Write(redacted)
	if err != nil {
		return 0, err
	}
	if n != len(redacted) {
		return 0, io.ErrShortWrite
	}
	return len(p), nil
}

// StreamingRedactingWriter is the chunk-safe variant of RedactingWriter. It
// retains a short suffix between writes and must be flushed at stream end.
type StreamingRedactingWriter struct {
	Next     io.Writer
	Redactor *secretmask.Redactor
	stream   *secretmask.StreamingRedactor
}

func (w *StreamingRedactingWriter) Write(p []byte) (int, error) {
	if w == nil || w.Next == nil {
		return len(p), nil
	}
	if w.stream == nil {
		w.stream = secretmask.NewStreamingRedactor(w.Redactor)
	}
	redacted := []byte(w.stream.RedactChunk(string(p)))
	if len(redacted) == 0 {
		return len(p), nil
	}
	n, err := w.Next.Write(redacted)
	if err != nil {
		return 0, err
	}
	if n != len(redacted) {
		return 0, io.ErrShortWrite
	}
	return len(p), nil
}

// Flush forwards the final retained suffix. Callers that stream output should
// invoke this after the subprocess exits so trailing bytes are not delayed.
func (w *StreamingRedactingWriter) Flush() error {
	if w == nil || w.Next == nil || w.stream == nil {
		return nil
	}
	pending := w.stream.Flush()
	if pending == "" {
		return nil
	}
	n, err := w.Next.Write([]byte(pending))
	if err != nil {
		return err
	}
	if n != len(pending) {
		return io.ErrShortWrite
	}
	return nil
}

// Result contains bounded diagnostic output and execution metadata.
type Result struct {
	Command        []string
	DisplayCommand string
	OperationID    string
	Stdout         string
	Stderr         string
	ExitCode       int
	Signal         string
	Duration       time.Duration
	Truncated      bool
}

// DiagnosticOutput returns the useful captured tail for a failed command.
// Output is already bounded and redacted; when capture reached a limit, the
// suffix is annotated so callers do not present an incomplete diagnostic as
// the complete command output.
func (r Result) DiagnosticOutput() string {
	parts := make([]string, 0, 2)
	if text := strings.TrimSpace(r.Stderr); text != "" {
		parts = append(parts, text)
	}
	if text := strings.TrimSpace(r.Stdout); text != "" {
		parts = append(parts, text)
	}
	output := strings.Join(parts, "\n")
	if !r.Truncated || output == "" {
		return output
	}
	return output + "\n(additional output omitted)"
}

// Run executes binary with args and captures bounded, redacted output from
// both streams. The returned error is the original execution error wrapped
// with the display-safe command; output remains available in Result.
func Run(ctx context.Context, binary string, args []string, options Options) (Result, error) {
	ctx = nonNilContext(ctx)
	if options.OperationID == "" {
		options.OperationID = status.OperationID(ctx)
	}
	cmd := exec.CommandContext(
		ctx,
		binary,
		args...) // #nosec G204 -- caller controls the intended subprocess
	cmd.Dir = options.Dir
	if options.Env != nil {
		cmd.Env = append(os.Environ(), options.Env...)
	}
	cmd.Stdin = options.Stdin
	redactor := commandRedactor(options)
	result, err := runCommand(cmd, redactor, streams{
		stdout: options.Stdout, diagnostic: options.Diagnostic, onStart: options.OnStart,
	})
	err = withContextError(ctx, err)
	result.OperationID = options.OperationID
	return result, err
}

func nonNilContext(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

func commandRedactor(options Options) *secretmask.Redactor {
	redactor := options.Redactor
	if len(options.Env) > 0 {
		redactor = secretmask.Combine(redactor, secretmask.NewEnvironmentRedactor(options.Env))
	}
	if len(options.SensitiveValues) == 0 {
		return redactor
	}
	entries := make([]string, 0, len(options.SensitiveValues))
	for i, value := range options.SensitiveValues {
		entries = append(entries, fmt.Sprintf("DEVSY_SENSITIVE_%d=%s", i, value))
	}
	return secretmask.Combine(redactor, secretmask.NewRedactor(entries))
}

func withContextError(ctx context.Context, err error) error {
	if err == nil || ctx.Err() == nil {
		return err
	}
	return fmt.Errorf("%w: %w", ctx.Err(), err)
}

// RunCommand executes an already-configured command with bounded, redacted
// stdout and stderr capture. Existing command setup such as an explicit
// environment, working directory, or stdin is preserved.
func RunCommand(cmd *exec.Cmd, redactor *secretmask.Redactor) (Result, error) {
	return runCommand(cmd, redactor, streams{})
}

func startAndWait(cmd *exec.Cmd, onStart func(pid int)) error {
	if err := cmd.Start(); err != nil {
		return err
	}
	if onStart != nil {
		onStart(cmd.Process.Pid)
	}
	return cmd.Wait()
}

func runCommand(cmd *exec.Cmd, redactor *secretmask.Redactor, dest streams) (Result, error) {
	if cmd == nil {
		return Result{}, errors.New("subprocess command is nil")
	}
	out := NewBuffer(redactor)
	errOut := NewBuffer(redactor)
	outDiag := diagnosticWriter(dest.diagnostic.Stdout, redactor)
	errDiag := diagnosticWriter(dest.diagnostic.Stderr, redactor)
	cmd.Stdout = teeWriter(out, dest.stdout, outDiag)
	cmd.Stderr = teeWriter(errOut, nil, errDiag)
	binary := cmd.Path
	args := []string(nil)
	if len(cmd.Args) > 0 {
		if binary == "" {
			binary = cmd.Args[0]
		}
		args = cmd.Args[1:]
	}

	started := time.Now()
	err := startAndWait(cmd, dest.onStart)
	// Flush before publishing the outcome so trailing bytes are not lost on
	// any exit path, including a failed start.
	flushDiagnostic(outDiag)
	flushDiagnostic(errDiag)
	result := Result{
		Command:        append([]string(nil), cmd.Args...),
		DisplayCommand: displayCommand(binary, args, redactor),
		Stdout:         out.String(),
		Stderr:         errOut.String(),
		Duration:       time.Since(started),
		Truncated:      out.Truncated() || errOut.Truncated(),
		ExitCode:       0,
	}
	if err != nil {
		result.ExitCode = -1
		if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
			result.ExitCode = exitErr.ExitCode()
			result.Signal = processSignal(exitErr.ProcessState)
		}
		return result, fmt.Errorf("run %s: %w", result.DisplayCommand, err)
	}
	return result, nil
}

// teeWriter returns a writer that feeds the bounded buffer first, then the
// optional functional and diagnostic destinations.
func teeWriter(buf *Buffer, functional io.Writer, diag *StreamingRedactingWriter) io.Writer {
	writers := []io.Writer{buf}
	if functional != nil {
		writers = append(writers, functional)
	}
	if diag != nil {
		writers = append(writers, diag)
	}
	if len(writers) == 1 {
		return buf
	}
	return io.MultiWriter(writers...)
}

func flushDiagnostic(w *StreamingRedactingWriter) {
	if w != nil {
		_ = w.Flush()
	}
}

func processSignal(state *os.ProcessState) string {
	if state == nil {
		return ""
	}
	// ProcessState.String is portable and includes the signal name for a
	// signaled process (for example, "signal: killed").
	text := state.String()
	if signal, ok := strings.CutPrefix(text, "signal: "); ok {
		return signal
	}
	return ""
}

func displayCommand(binary string, args []string, redactor *secretmask.Redactor) string {
	parts := append([]string{binary}, args...)
	for i := range parts {
		if redactor != nil {
			parts[i] = redactor.Redact(parts[i])
		}
		if strings.ContainsAny(parts[i], " \t\n\"") {
			parts[i] = fmt.Sprintf("%q", parts[i])
		}
	}
	return strings.Join(parts, " ")
}

// Buffer is a bounded, redacting io.Writer for subprocess output.
type Buffer struct {
	mu        sync.Mutex
	stream    *secretmask.StreamingRedactor
	data      []byte
	lines     int
	truncated bool
}

// NewBuffer creates a bounded output buffer.
func NewBuffer(redactor *secretmask.Redactor) *Buffer {
	return &Buffer{
		stream: secretmask.NewStreamingRedactor(redactor),
		data:   make([]byte, 0, 4096),
	}
}

func (b *Buffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	text := []byte(b.stream.RedactChunk(string(p)))
	b.appendLocked(text)
	return len(p), nil
}

func (b *Buffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.appendLocked([]byte(b.stream.Flush()))
	return string(b.data)
}

func (b *Buffer) Truncated() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.truncated
}

func (b *Buffer) appendLocked(text []byte) {
	if len(text) == 0 {
		return
	}
	b.data = append(b.data, text...)
	if len(b.data) > MaxCapturedBytes {
		b.data = b.data[len(b.data)-MaxCapturedBytes:]
		b.truncated = true
	}
	if lines := strings.Count(string(b.data), "\n"); lines > MaxCapturedLines {
		cut := 0
		seen := 0
		for i, value := range slices.Backward(b.data) {
			if value == '\n' {
				seen++
				if seen == MaxCapturedLines {
					cut = i + 1
					break
				}
			}
		}
		b.data = b.data[cut:]
		b.truncated = true
	}
	b.lines = strings.Count(string(b.data), "\n")
}
