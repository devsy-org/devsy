package clientimplementation

import (
	"encoding/json"
	"strings"

	"github.com/devsy-org/devsy/internal/clierr"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
)

func reportedError(output string) error {
	for line := range strings.SplitSeq(output, "\n") {
		var envelope config.ErrorEnvelope
		if json.Unmarshal([]byte(strings.TrimSpace(line)), &envelope) != nil {
			continue
		}
		if envelope.Kind != config.KindError || envelope.Message == "" ||
			envelope.Code == string(clierr.CodeUnknown) {
			continue
		}
		return &clierr.CLIError{
			Code:    clierr.Code(envelope.Code),
			Message: envelope.Message,
			Hint:    envelope.Hint,
		}
	}
	return nil
}
