package workspaceaddress

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"

	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/gofrs/flock"
)

type Settings struct {
	Enabled bool
	Port    int
}

func LoadSettings(devsyConfig *config.Config) (Settings, error) {
	settings := Settings{
		Enabled: devsyConfig.ContextOption(
			config.ContextOptionWorkspaceAddresses,
		) != config.BoolFalse,
		Port: DefaultPort,
	}
	value := devsyConfig.ContextOption(config.ContextOptionWorkspaceAddressPort)
	if value == "" {
		return settings, nil
	}
	port, err := strconv.Atoi(value)
	if err != nil || port < 1024 || port > 65535 {
		if !settings.Enabled {
			return settings, nil
		}
		return settings, fmt.Errorf("%s must be a port from 1024 to 65535, got %q",
			config.ContextOptionWorkspaceAddressPort, value)
	}
	settings.Port = port
	return settings, nil
}

func Publish(ctx context.Context, contextName, workspaceID string, port int) (string, error) {
	registry, err := Open()
	if err != nil {
		return "", err
	}
	record, err := registry.Register(ctx, contextName, workspaceID)
	if err != nil {
		return "", err
	}
	running, err := registry.EnsureRouter(ctx, port)
	if err != nil {
		return "", err
	}
	return URL(running.Scheme, record.Name, running.Port), nil
}

func Unpublish(contextName, workspaceID string) {
	registry, err := Open()
	if err == nil {
		err = registry.Withdraw(context.Background(), contextName, workspaceID)
	}
	if err != nil {
		log.Warnf("remove the address of workspace %s: %v", workspaceID, err)
	}
}

func (r Registry) Withdraw(ctx context.Context, contextName, workspaceID string) error {
	if err := r.Remove(contextName, workspaceID); err != nil {
		return err
	}
	records, err := r.List()
	if err != nil || len(records) > 0 {
		return err
	}
	return r.awaitRouterExit(ctx)
}

func (r Registry) awaitRouterExit(ctx context.Context) error {
	path := filepath.Join(r.dir, routerLockName)
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, routerExitBudget)
	defer cancel()
	lock := flock.New(path)
	if _, err := lock.TryLockContext(ctx, routerStartPoll); err != nil {
		return fmt.Errorf("wait for the address router to exit: %w", err)
	}
	return lock.Unlock()
}
