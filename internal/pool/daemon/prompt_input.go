package daemon

import (
	"errors"

	"github.com/devsy-org/devsy/internal/pool/provider"
)

var errPrompt = errors.New("prompt_file must be an absolute regular file of at most 1 MiB")

const maxPromptBytes = provider.MaxExecStdin

func loadPrompt(path string) ([]byte, error) {
	if path == "" {
		return nil, nil
	}
	return readPrompt(path)
}
