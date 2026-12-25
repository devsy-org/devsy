package agentworkspace

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/devsy-org/devsy/pkg/log"
	"github.com/devsy-org/devsy/pkg/provider"
)

// InitContentFolder reports whether content or a fallback configuration permits
// source reuse; that result does not indicate ownership of the content directory.
func InitContentFolder(
	ctx context.Context,
	workspaceInfo *provider.AgentWorkspaceInfo,
) (bool, error) {
	state, err := initContentFolder(ctx, workspaceInfo)
	return state.skipSource, err
}

type contentFolderState struct {
	existed    bool
	skipSource bool
}

func initContentFolder(
	ctx context.Context,
	workspaceInfo *provider.AgentWorkspaceInfo,
) (contentFolderState, error) {
	if err := recoverInterruptedClone(workspaceInfo); err != nil {
		return contentFolderState{}, err
	}

	exists, err := contentFolderExists(workspaceInfo.ContentFolder)
	state := contentFolderState{existed: exists, skipSource: exists}
	if err != nil {
		return state, err
	}
	if exists {
		if err := downloadWorkspaceBinaries(ctx, workspaceInfo); err != nil {
			// Initialization cleanup must not own content that predates this attempt.
			return state, &existingContentPreparationError{cause: err}
		}
		return state, nil
	}

	if err := createContentFolder(workspaceInfo.ContentFolder); err != nil {
		return state, err
	}

	if err := downloadWorkspaceBinaries(ctx, workspaceInfo); err != nil {
		_ = os.RemoveAll(workspaceInfo.ContentFolder)
		return state, err
	}

	if workspaceInfo.LastDevContainerConfig != nil {
		if err := ensureLastDevContainerJson(workspaceInfo); err != nil {
			log.Errorf("ensure devcontainer.json: %v", err)
		}
		state.skipSource = true
	}

	return state, nil
}

func cloneMarkerPath(content string) string {
	return filepath.Join(filepath.Dir(content), "."+filepath.Base(content)+".clone-unfinished")
}

func beforeResetPath(content string) string {
	return filepath.Join(filepath.Dir(content), "."+filepath.Base(content)+".before-reset")
}

func recoverInterruptedClone(workspaceInfo *provider.AgentWorkspaceInfo) error {
	content := workspaceInfo.ContentFolder
	if content == "" || workspaceInfo.Workspace == nil ||
		workspaceInfo.Workspace.Source.GitRepository == "" {
		return nil
	}

	_, markerErr := os.Stat(cloneMarkerPath(content))
	unfinished := markerErr == nil
	if unfinished {
		log.Warnf("an earlier clone was interrupted, removing its partial files")
		if err := forceRemoveAll(content); err != nil {
			return fmt.Errorf("remove partial clone: %w", err)
		}
	}
	if err := restoreBeforeReset(content); err != nil {
		return err
	}
	if !unfinished {
		return nil
	}
	return os.Remove(cloneMarkerPath(content))
}

func restoreBeforeReset(content string) error {
	previous := beforeResetPath(content)
	kept, err := contentFolderExists(previous)
	if err != nil || !kept {
		return err
	}
	occupied, err := contentFolderExists(content)
	if err != nil || occupied {
		return err
	}
	log.Warnf("an earlier reset was interrupted, restoring the files from before it")
	if err := os.Rename(previous, content); err != nil {
		return fmt.Errorf("restore files from before the reset: %w", err)
	}
	return nil
}

type existingContentPreparationError struct {
	cause error
}

func (e *existingContentPreparationError) Error() string { return e.cause.Error() }

func (e *existingContentPreparationError) Unwrap() error { return e.cause }

func contentFolderExists(path string) (bool, error) {
	_, err := os.Stat(path)
	if err == nil {
		log.Debugf("workspace folder already exists: path=%s", path)
		return true, nil
	}
	if os.IsNotExist(err) {
		return false, nil
	}
	return false, err
}

func createContentFolder(path string) error {
	log.Debugf("create content folder: path=%s", path)
	if err := os.MkdirAll(path, 0o750); err != nil {
		return fmt.Errorf("make workspace folder: %w", err)
	}
	return nil
}
