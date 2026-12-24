// Package clilog keeps a small, redacted log file of what the CLI warned about
// and which commands failed, so a bug report has something to show.
package clilog

import (
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sync"

	"github.com/devsy-org/devsy/logging"
	"github.com/devsy-org/devsy/logging/redact"
)

const (
	FileName       = "cli.log"
	RotatedName    = "cli.log.1"
	defaultMaxSize = 2 << 20
)

type File struct {
	mu      sync.Mutex
	dataDir string
	path    string
	maxSize int64
}

func New(dataDir string) *File {
	return &File{
		dataDir: dataDir,
		path:    filepath.Join(Dir(dataDir), FileName),
		maxSize: defaultMaxSize,
	}
}

func Dir(dataDir string) string {
	return filepath.Join(dataDir, "state", "logs")
}

func (f *File) Write(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if _, err := os.Stat(f.dataDir); errors.Is(err, fs.ErrNotExist) {
		return len(p), nil
	}
	if err := os.MkdirAll(filepath.Dir(f.path), 0o700); err != nil {
		return 0, err
	}
	if info, err := os.Stat(f.path); err == nil && info.Size()+int64(len(p)) > f.maxSize {
		if err := os.Rename(f.path, filepath.Join(filepath.Dir(f.path), RotatedName)); err != nil {
			return 0, err
		}
	}
	file, err := os.OpenFile(f.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return 0, err
	}
	n, err := file.Write(p)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	return n, err
}

type Failure struct {
	Command string
	Code    string
	Message string
}

func (f *File) RecordFailure(failure Failure, environment []string) {
	redactor := redact.New(redact.Options{Environment: environment})
	handler := logging.NewHandler(f, logging.HandlerOptions{
		Format:   logging.FormatJSON,
		Redactor: redactor,
	})
	slog.New(handler).Error("command failed",
		slog.String("command", failure.Command),
		slog.String("code", failure.Code),
		slog.String("error", redactor.RedactDiagnostic(failure.Message)),
	)
}
