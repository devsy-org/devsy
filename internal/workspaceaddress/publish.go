package workspaceaddress

import (
	"context"
	"fmt"
	"strconv"

	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/log"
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
	return URL(record.Name, running.Port), nil
}

func Unpublish(contextName, workspaceID string) {
	registry, err := Open()
	if err == nil {
		err = registry.Remove(contextName, workspaceID)
	}
	if err != nil {
		log.Warnf("remove the address of workspace %s: %v", workspaceID, err)
	}
}
