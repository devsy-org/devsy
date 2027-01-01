package up

import (
	"context"
	"fmt"

	"github.com/devsy-org/devsy/internal/workspaceaddress"
	client2 "github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/log"
)

func (cmd *UpCmd) publishAddress(ctx context.Context, args *finalizeUpArgs) {
	client, ok := args.client.(client2.WorkspaceClient)
	if !ok {
		return
	}
	settings, err := workspaceaddress.LoadSettings(args.devsyConfig)
	if err != nil {
		log.Warnf("workspace address: %v", err)
		return
	}
	if !settings.Enabled {
		workspaceaddress.Unpublish(client.Context(), client.Workspace())
		return
	}
	url, err := publishWhileUp(ctx, client, func() (string, error) {
		return workspaceaddress.Publish(ctx, client.Context(), client.Workspace(), settings.Port)
	})
	if err != nil {
		log.Warnf("workspace address: %v", err)
		return
	}
	if url != "" && !args.emitJSON {
		_, _ = fmt.Fprintf(args.out, "Workspace address: %s\n", url)
	}
}

func publishWhileUp(
	ctx context.Context,
	client client2.BaseWorkspaceClient,
	publish func() (string, error),
) (string, error) {
	if err := client.Lock(ctx); err != nil {
		return "", fmt.Errorf("lock workspace: %w", err)
	}
	defer client.Unlock()
	status, err := client.Status(ctx, client2.StatusOptions{})
	if err != nil {
		return "", fmt.Errorf("check workspace status: %w", err)
	}
	if status == client2.StatusStopped || status == client2.StatusNotFound {
		return "", nil
	}
	return publish()
}
