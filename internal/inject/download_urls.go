package inject

import (
	"net/url"
	"strings"

	"github.com/devsy-org/devsy/pkg/config"
)

const (
	AmdUrl             = config.BinaryName + "-linux-amd64"
	ArmUrl             = config.BinaryName + "-linux-arm64"
	BinNamePlaceholder = "${BIN_NAME}"
)

type DownloadURLs struct {
	Base string
	Amd  string
	Arm  string

	PreferredAmd string
	PreferredArm string
}

func (u *DownloadURLs) PreferWorkspaceAgent(baseURL string) {
	u.PreferredAmd = binaryURL(baseURL, config.WorkspaceAgentFileName("amd64"))
	u.PreferredArm = binaryURL(baseURL, config.WorkspaceAgentFileName("arm64"))
}

func binaryURL(baseURL, binary string) string {
	if strings.Contains(baseURL, BinNamePlaceholder) {
		return strings.Replace(strings.TrimSuffix(baseURL, "/"), BinNamePlaceholder, binary, 1)
	}
	joined, _ := url.JoinPath(baseURL, binary)
	return joined
}

func NewDownloadURLs(baseUrl string) *DownloadURLs {
	var amdUrl, armUrl string

	// replace ${BIN_NAME} with binary name
	if strings.Contains(baseUrl, BinNamePlaceholder) {
		baseUrl = strings.TrimSuffix(baseUrl, "/")
		amdUrl = strings.Replace(baseUrl, BinNamePlaceholder, AmdUrl, 1)
		armUrl = strings.Replace(baseUrl, BinNamePlaceholder, ArmUrl, 1)
	} else {
		amdUrl, _ = url.JoinPath(baseUrl, AmdUrl)
		armUrl, _ = url.JoinPath(baseUrl, ArmUrl)
	}

	return &DownloadURLs{
		Base: baseUrl,
		Amd:  amdUrl,
		Arm:  armUrl,
	}
}
