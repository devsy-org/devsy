package cmd

import (
	"maps"
	"os"
	"slices"

	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/log"
	devssh "github.com/devsy-org/devsy/pkg/ssh"
	"github.com/devsy-org/devsy/pkg/workspace"
)

func repairSSHConfigs() {
	for _, path := range managedSSHConfigPaths() {
		result, err := devssh.RepairConfig(path)
		if err != nil {
			log.Warnf("could not check the SSH config %s: %v", path, err)
			continue
		}
		if result.Changed() {
			log.Warnf(
				"repaired unsafe Devsy entries in %s (rewritten: %v, removed: %v). "+
					"Run 'devsy workspace up' to recreate a removed entry",
				path, result.Rewritten, result.Removed,
			)
		}
	}
}

func managedSSHConfigPaths() []string {
	configured := []string{""}
	for name, contextConfig := range savedContexts() {
		include := contextConfig.Options[config.ContextOptionSSHConfigIncludePath].Value
		configured = append(configured, include)
		configured = append(configured, workspaceSSHConfigPaths(name)...)
	}

	resolved := map[string]struct{}{}
	for _, path := range configured {
		if absolute, err := devssh.ResolveSSHConfigPath(path); err == nil {
			resolved[absolute] = struct{}{}
		}
	}
	return slices.Sorted(maps.Keys(resolved))
}

func savedContexts() map[string]*config.ContextConfig {
	configFile, err := config.NewReadOnlyPathManager().ConfigFilePath()
	if err != nil {
		return nil
	}
	if _, err := os.Stat(configFile); err != nil {
		return nil
	}
	devsyConfig, err := config.LoadConfig("", "")
	if err != nil {
		log.Debugf("load config for the SSH config check: %v", err)
		return nil
	}
	return devsyConfig.Contexts
}

func workspaceSSHConfigPaths(contextName string) []string {
	workspaces, err := workspace.ListLocalWorkspaces(contextName, false)
	if err != nil {
		log.Debugf("list workspaces for the SSH config check: %v", err)
		return nil
	}

	var paths []string
	for _, ws := range workspaces {
		paths = append(paths, ws.SSHConfigPath, ws.SSHConfigIncludePath)
	}
	return paths
}
