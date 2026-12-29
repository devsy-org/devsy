package agenttask

import (
	"bytes"
	"io"
	"os"
	"strings"
	"sync"
)

const (
	minSecretBytes = 4
	maxLineBytes   = 64 << 10
	tailBytes      = 8 << 10
	maskText       = "****"
)

type lineWriter struct {
	mu      sync.Mutex
	out     io.Writer
	secrets []string
	pending []byte
	last    string
	tail    []byte
}

func newLineWriter(out io.Writer, secrets []string) *lineWriter {
	w := &lineWriter{out: out}
	for _, secret := range secrets {
		if len(secret) >= minSecretBytes {
			w.secrets = append(w.secrets, secret)
		}
	}
	return w
}

func maskedValues() []string {
	var values []string
	for name := range strings.SplitSeq(os.Getenv(maskVariable), ",") {
		if name == "" {
			continue
		}
		values = append(values, os.Getenv(name))
	}
	return values
}

func (w *lineWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.pending = append(w.pending, p...)
	for {
		end := bytes.IndexByte(w.pending, '\n')
		if end < 0 {
			if len(w.pending) < maxLineBytes {
				return len(p), nil
			}
			end = len(w.pending) - 1
		}
		w.emit(w.pending[:end+1])
		w.pending = w.pending[end+1:]
	}
}

func (w *lineWriter) Flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.pending) > 0 {
		w.emit(w.pending)
		w.pending = nil
	}
}

func (w *lineWriter) mask(text string) string {
	for _, secret := range w.secrets {
		text = strings.ReplaceAll(text, secret, maskText)
	}
	return text
}

func (w *lineWriter) emit(line []byte) {
	for _, secret := range w.secrets {
		line = bytes.ReplaceAll(line, []byte(secret), []byte(maskText))
	}
	_, _ = w.out.Write(line)
	if text := strings.TrimSpace(string(line)); text != "" {
		w.last = clip(text)
	}
	if w.tail == nil {
		return
	}
	if len(line) >= tailBytes {
		w.tail = append(w.tail[:0], line[len(line)-tailBytes:]...)
		return
	}
	w.tail = append(w.tail, line...)
	w.tail = w.tail[max(0, len(w.tail)-tailBytes):]
}
