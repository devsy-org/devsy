package specbuild

import (
	"encoding/json"

	"github.com/devsy-org/devsy/pkg/devcontainer/config"
)

type loadedConfig struct {
	conf *config.DevContainerConfig
	raw  policyFields
}

// Policy distinguishes port numbers from strings. The shared type does not.
type policyFields struct {
	AppPort      any
	ForwardPorts any
	CapDrop      []string
}

func decodeLoaded(data []byte) (loadedConfig, error) {
	loaded := loadedConfig{conf: &config.DevContainerConfig{}}
	if json.Unmarshal(data, loaded.conf) != nil || json.Unmarshal(data, &loaded.raw) != nil {
		return loadedConfig{}, refused("config")
	}
	return loaded, nil
}

func mergeLoaded(parent, child loadedConfig) (loadedConfig, error) {
	if parent.conf == nil {
		return child, nil
	}
	if field := clearedPolicyArray(parent.conf, child.conf); field != "" {
		return loadedConfig{}, refused(field)
	}
	if clears(parent.raw.CapDrop, child.raw.CapDrop) {
		return loadedConfig{}, refused("capDrop")
	}
	raw := child.raw
	if child.conf.AppPort == nil {
		raw.AppPort = parent.raw.AppPort
	}
	if child.conf.ForwardPorts == nil {
		raw.ForwardPorts = parent.raw.ForwardPorts
	}
	if raw.CapDrop == nil {
		raw.CapDrop = parent.raw.CapDrop
	}
	return loadedConfig{conf: config.MergeExtendsConfigs(parent.conf, child.conf), raw: raw}, nil
}

// An empty override must not hide inherited settings from spawn policy.
func clearedPolicyArray(parent, child *config.DevContainerConfig) string {
	switch {
	case clears(parent.RunArgs, child.RunArgs):
		return "runArgs"
	case clears(parent.CapAdd, child.CapAdd):
		return "capAdd"
	case clears(parent.SecurityOpt, child.SecurityOpt):
		return "securityOpt"
	case clears(parent.Mounts, child.Mounts):
		return "mounts"
	}
	return ""
}

func clears[T any](parent, child []T) bool {
	return len(parent) > 0 && child != nil && len(child) == 0
}

func (l loadedConfig) document() (document, error) {
	conf, err := config.MigrateLegacyFields(l.conf)
	var doc document
	if err != nil || decode(conf, &doc, "config") != nil {
		return nil, refused("config")
	}
	if l.raw.AppPort != nil {
		doc["appPort"] = l.raw.AppPort
	}
	if l.raw.ForwardPorts != nil {
		doc["forwardPorts"] = l.raw.ForwardPorts
	}
	if l.raw.CapDrop != nil {
		doc["capDrop"] = l.raw.CapDrop
	}
	return doc, nil
}
