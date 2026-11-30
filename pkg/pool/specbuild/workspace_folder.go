package specbuild

import (
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/devsy-org/devsy/pkg/pool/spawnpolicy"
)

const (
	fieldWorkspaceFolder  = "workspaceFolder"
	workspaceFolderPrefix = "/workspaces/"
)

func workspaceFolder(req Request, declared string) string {
	if req.ContainerWorkspaceFolder != "" {
		return req.ContainerWorkspaceFolder
	}
	if declared != "" {
		return declared
	}
	return defaultWorkspaceFolder(req.SourceDir)
}

func defaultWorkspaceFolder(source string) string {
	return workspaceFolderPrefix + filepath.Base(source)
}

var workspaceFolderElement = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

func validWorkspaceFolder(folder string) bool {
	const maxFolderBytes = 255
	const maxElementBytes = 128
	if len(folder) > maxFolderBytes || !strings.HasPrefix(folder, workspaceFolderPrefix) ||
		path.Clean(folder) != folder {
		return false
	}
	for element := range strings.SplitSeq(strings.TrimPrefix(folder, workspaceFolderPrefix), "/") {
		if len(element) > maxElementBytes || !workspaceFolderElement.MatchString(element) {
			return false
		}
	}
	return true
}

func refusedWorkspaceFolder() error {
	return &spawnpolicy.Refusal{
		Reason: spawnpolicy.ReasonWorkspaceFolder,
		Field:  fieldWorkspaceFolder,
	}
}
