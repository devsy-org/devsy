package devcontainer

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"

	"github.com/devsy-org/devsy/pkg/config"
	devcontainerconfig "github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/encoding"
	"github.com/devsy-org/devsy/pkg/provider"
)

func defaultContainerName(runnerID string) string {
	const maxLength = 63
	name := provider.ProviderNameRegEx.ReplaceAllString(strings.ToLower(runnerID), "-")
	if strings.Trim(name, "-") == "" {
		return ""
	}
	return encoding.SafeConcatNameMax([]string{config.BinaryName, name}, maxLength)
}

func identityContainerName(runnerID string, idLabels []string) string {
	name := defaultContainerName(runnerID)
	if name == "" {
		return ""
	}
	labels := devcontainerconfig.GetIDLabels(runnerID, idLabels)
	identity := devcontainerconfig.ComputeDevContainerID(devcontainerconfig.ListToObject(labels))
	digest := sha256.Sum256([]byte(runnerID + "\x00" + identity))
	return encoding.SafeConcatNameMax([]string{name, hex.EncodeToString(digest[:6])}, 63)
}
