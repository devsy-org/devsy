package batch

import (
	"io"
	"sync"

	"github.com/devsy-org/devsy/internal/secretmask"
)

type maskedWriter struct {
	mu       sync.Mutex
	out      io.Writer
	redactor *secretmask.StreamingRedactor
}

func newMaskedWriter(out io.Writer, env []string) *maskedWriter {
	base := secretmask.NewRedactor(env)
	return &maskedWriter{out: out, redactor: secretmask.NewStreamingRedactor(base)}
}

func (w *maskedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if _, err := io.WriteString(w.out, w.redactor.RedactChunk(string(p))); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (w *maskedWriter) Flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	_, _ = io.WriteString(w.out, w.redactor.Flush())
}
