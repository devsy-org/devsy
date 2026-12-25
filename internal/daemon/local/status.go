package local

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/devsy-org/devsy/internal/core"
	"github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/client/clientimplementation"
	"github.com/devsy-org/devsy/pkg/config"
)

const statusTimeout = 15 * time.Second

func (d *Daemon) handleStatus(w http.ResponseWriter, r *http.Request) {
	d.touch()

	name := r.URL.Query().Get("name")
	if name == "" {
		http.Error(w, "name is required", http.StatusBadRequest)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), statusTimeout)
	defer cancel()

	status, err := workspaceStatus(ctx, name)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	writeJSON(w, status)
}

func workspaceStatus(ctx context.Context, name string) (client.WorkspaceStatus, error) {
	opts := core.StatusOptions{ContainerStatus: true}
	if _, err := clientimplementation.DecodeOptionsFromEnv(
		config.EnvFlagsStatus, &opts.StatusOptions,
	); err != nil {
		return client.WorkspaceStatus{}, fmt.Errorf("decode status options: %w", err)
	}
	devsyConfig, err := config.LoadConfig("", "")
	if err != nil {
		return client.WorkspaceStatus{}, err
	}
	workspaceClient, err := core.Open(ctx, devsyConfig, name, "")
	if err != nil {
		return client.WorkspaceStatus{}, err
	}
	return core.Status(ctx, workspaceClient, opts)
}
