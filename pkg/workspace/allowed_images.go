package workspace

import (
	"fmt"
	"slices"

	providerpkg "github.com/devsy-org/devsy/pkg/provider"
)

// keepAllowedImages saves the list so that later starts are held to it. A new
// list replaces the old one.
func keepAllowedImages(
	provider *providerpkg.ProviderConfig,
	workspace *providerpkg.Workspace,
	requested []string,
) error {
	if len(requested) == 0 && len(workspace.AllowedImages) == 0 {
		return nil
	}
	if provider.IsProxyProvider() || provider.IsDaemonProvider() {
		return fmt.Errorf(
			"provider %s builds workspaces itself, so a list of allowed images cannot be enforced",
			provider.Name)
	}
	if len(requested) == 0 || slices.Equal(workspace.AllowedImages, requested) {
		return nil
	}
	workspace.AllowedImages = requested
	if err := providerpkg.SaveWorkspaceConfig(workspace); err != nil {
		return fmt.Errorf("save workspace: %w", err)
	}
	return nil
}
