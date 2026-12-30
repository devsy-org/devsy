package workspace

import (
	"context"
	"fmt"

	"github.com/devsy-org/devsy/pkg/config"
)

// CheckExists reports whether a matching workspace exists. Unlike Exists it
// returns lookup failures and context cancellation instead of reporting the
// workspace as missing.
func CheckExists(
	ctx context.Context,
	devsyConfig *config.Config,
	opts LookupOptions,
) (bool, error) {
	found, err := findWorkspace(ctx, devsyConfig, opts)
	if err != nil {
		return false, err
	}
	if found != nil {
		return true, nil
	}

	return false, ctx.Err()
}

func requireUnusedID(ctx context.Context, cfg *config.Config, opts LookupOptions) error {
	found, err := CheckExists(ctx, cfg, opts)
	if err != nil {
		return fmt.Errorf("check workspace %q before creating it: %w", opts.ID, err)
	}
	if found {
		return fmt.Errorf("workspace %q already exists; choose an unused ID", opts.ID)
	}
	return nil
}
