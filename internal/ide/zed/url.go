package zed

import (
	"net/url"
	"strings"
)

func buildOpenURL(sshHost, workspaceFolder string) string {
	if !strings.HasPrefix(workspaceFolder, "/") {
		workspaceFolder = "/" + workspaceFolder
	}

	return (&url.URL{Scheme: "zed", Host: "ssh", Path: "/" + sshHost + workspaceFolder}).String()
}
