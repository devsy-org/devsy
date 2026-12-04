package agentworkspace

import (
	"context"
	"fmt"
	"os"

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
