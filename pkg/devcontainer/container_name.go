package devcontainer

import (
	"strings"

	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/encoding"
	"github.com/devsy-org/devsy/pkg/provider"
)

func defaultContainerName(runnerID string) string {
	const maxLength = 63
	name := provider.ProviderNameRegEx.ReplaceAllString(strings.ToLower(runnerID), "-")
	name = strings.Trim(name, "-")
	if name == "" {
		return ""
	}
	return encoding.SafeConcatNameMax([]string{config.BinaryName, name}, maxLength)
}
