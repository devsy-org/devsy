package agentworkspace

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/devsy-org/devsy/pkg/log"
	provider2 "github.com/devsy-org/devsy/pkg/provider"
)

const replacedWorkspacesDir = "replaced-workspaces"

func removeReplacedFolder(replaced, replacement *provider2.AgentWorkspaceInfo) error {
	content := replaced.ContentFolder
	keep, err := hasOwnedContent(content, replaced.Workspace.Source.LocalFolder)
	if err != nil {
		return fmt.Errorf("read the files of the workspace being replaced: %w", err)
	}

	if !keep {
		removeFolder(replaced.Origin)
		return nil
	}
	return replaceKeepingContent(replaced, replacement)
}

func replaceKeepingContent(replaced, replacement *provider2.AgentWorkspaceInfo) error {
	content := replaced.ContentFolder
	sameSource := replaced.Workspace.Source.String() == replacement.Workspace.Source.String()
	aside := ""
	if !sameSource || isWithin(content, replaced.Origin) {
		var err error
		if aside, err = setContentAside(replaced); err != nil {
			return err
		}
	}

	removeFolder(replaced.Origin)
	if sameSource {
		return reuseContent(replaced.Workspace.ID, aside, content)
	}
	log.Warnf(
		"workspace %s here was created by another Devsy setup from a different source. "+
			"Its files were moved to %s on the machine that runs the workspace",
		replaced.Workspace.ID, aside,
	)
	return nil
}

func removeFolder(dir string) {
	if err := forceRemoveAll(dir); err != nil {
		log.Errorf("remove workspace folder: %v", err)
	}
}

func reuseContent(workspaceID, aside, content string) error {
	log.Warnf(
		"workspace %s here was created by another Devsy setup. "+
			"Its container is replaced and its files are used again",
		workspaceID,
	)
	if aside == "" {
		return nil
	}
	return putContentBack(aside, content)
}

func hasOwnedContent(content, localFolder string) (bool, error) {
	if content == "" || content == localFolder {
		return false, nil
	}
	entries, err := os.ReadDir(content)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return len(entries) > 0, err
}

func isWithin(path, dir string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func setContentAside(replaced *provider2.AgentWorkspaceInfo) (string, error) {
	target, err := moveContentAside(replaced)
	if err != nil {
		return "", fmt.Errorf(
			"keep the files of the workspace being replaced, move %s elsewhere and retry: %w",
			replaced.ContentFolder, err,
		)
	}
	return target, nil
}

func moveContentAside(replaced *provider2.AgentWorkspaceInfo) (string, error) {
	contextDir, err := contextDirOf(replaced.Origin)
	if err != nil {
		return "", err
	}
	keepDir := filepath.Join(contextDir, replacedWorkspacesDir)
	if err := os.MkdirAll(keepDir, 0o750); err != nil {
		return "", err
	}
	name := replaced.Workspace.ID + "-" + time.Now().UTC().Format("20060102-150405") + "-"
	target, err := os.MkdirTemp(keepDir, name)
	if err != nil {
		return "", err
	}
	if err := os.Rename(replaced.ContentFolder, filepath.Join(target, "content")); err != nil {
		_ = os.Remove(target)
		return "", err
	}
	return target, nil
}

func putContentBack(aside, content string) error {
	if err := os.MkdirAll(filepath.Dir(content), 0o750); err != nil {
		return fmt.Errorf("restore workspace files from %s: %w", aside, err)
	}
	if err := os.Rename(filepath.Join(aside, "content"), content); err != nil {
		return fmt.Errorf("restore workspace files from %s: %w", aside, err)
	}
	_ = os.Remove(aside)
	_ = os.Remove(filepath.Dir(aside))
	return nil
}

func contextDirOf(workspaceDir string) (string, error) {
	for dir := workspaceDir; dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
		if filepath.Base(dir) == "workspaces" {
			return filepath.Dir(dir), nil
		}
	}
	return "", fmt.Errorf("unexpected workspace directory %s", workspaceDir)
}
