package netlimit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/devsy-org/devsy/internal/pool/egress"
)

const minEngine = 28

type container struct {
	HostConfig      hostConfig
	Config          containerConfig
	Mounts          []mount
	NetworkSettings networkSettings
}

type hostConfig struct {
	Privileged  bool
	NetworkMode string
	PidMode     string
	CapAdd      []string
	Devices     []any
}

type containerConfig struct {
	Env    []string
	Labels map[string]string
}

type mount struct {
	Source      string
	Destination string
}

type networkSettings struct {
	Networks map[string]any
}

var escapeCapabilities = []string{"ALL", "NET_ADMIN", "SYS_ADMIN", "SYS_MODULE", "SYS_RAWIO", "BPF"}

func inspect(ctx context.Context, d Docker, id string) (*container, error) {
	raw, err := d.Run(ctx, nil, "container", "inspect", id)
	if err != nil {
		return nil, err
	}
	var found []container
	if err := json.Unmarshal(raw, &found); err != nil || len(found) != 1 {
		return nil, fmt.Errorf("read the settings of container %s", id)
	}
	return &found[0], nil
}

func (c *container) escapes() error {
	if c.Config.Labels["com.docker.compose.project"] != "" {
		return errors.New("Docker Compose workspaces cannot be limited yet")
	}
	reasons := slices.Concat(
		c.HostConfig.sharing(), c.HostConfig.permissions(), c.sockets())
	if len(reasons) == 0 {
		return nil
	}
	return fmt.Errorf("the workspace could get around the limits because %s",
		strings.Join(reasons, ", and "))
}

func (h hostConfig) sharing() []string {
	var reasons []string
	if h.Privileged {
		reasons = append(reasons, "it is privileged")
	}
	if h.NetworkMode == "host" || strings.HasPrefix(h.NetworkMode, "container:") {
		reasons = append(reasons, "it shares another network ("+h.NetworkMode+")")
	}
	if h.PidMode == "host" {
		reasons = append(reasons, "it shares this computer's processes")
	}
	if len(h.Devices) > 0 {
		reasons = append(reasons, "it has devices from this computer")
	}
	return reasons
}

func (h hostConfig) permissions() []string {
	var reasons []string
	for _, capability := range h.CapAdd {
		name := strings.TrimPrefix(strings.ToUpper(capability), "CAP_")
		if slices.Contains(escapeCapabilities, name) {
			reasons = append(reasons, "it has the "+name+" permission")
		}
	}
	return reasons
}

func (c *container) sockets() []string {
	for _, m := range c.Mounts {
		if isRuntimeSocket(m.Source) || isRuntimeSocket(m.Destination) {
			return []string{"it can control Docker through " + m.Destination}
		}
	}
	return nil
}

func isRuntimeSocket(path string) bool {
	return strings.HasSuffix(path, "docker.sock") || strings.HasSuffix(path, "containerd.sock") ||
		strings.HasSuffix(path, "podman.sock") || path == "/var/run" || path == "/run"
}

func (c *container) holds(routes []egress.Route) error {
	for _, route := range routes {
		for _, assignment := range c.Config.Env {
			name, value, _ := strings.Cut(assignment, "=")
			if strings.Contains(value, route.Value) {
				return fmt.Errorf(
					"the workspace already has the %s key in its %s variable, so it can read it; "+
						"remove that from the dev container and recreate the workspace",
					route.Name, name)
			}
		}
	}
	return nil
}

const readEnvironments = "cat /etc/environment /run/devsy/secrets-env/* 2>/dev/null; true"

func readable(ctx context.Context, d Docker, id string, routes []egress.Route) error {
	if len(routes) == 0 {
		return nil
	}
	found, err := d.Run(ctx, nil, "exec", "--user", "0", id, "sh", "-c", readEnvironments)
	if err != nil {
		return fmt.Errorf("look for keys the workspace already has: %w", err)
	}
	for _, route := range routes {
		if strings.Contains(string(found), route.Value) {
			return fmt.Errorf(
				"the workspace already has the %s key as a secret or in /etc/environment, "+
					"so it can read it; remove that and recreate the workspace",
				route.Name)
		}
	}
	return nil
}

func checkEngine(ctx context.Context, d Docker) error {
	raw, err := d.Run(ctx, nil, "version", "--format", "{{.Server.Version}}")
	if err != nil {
		return fmt.Errorf("limits need Docker: %w", err)
	}
	version := strings.TrimSpace(string(raw))
	major, _, _ := strings.Cut(version, ".")
	number, err := strconv.Atoi(major)
	if err != nil || number < minEngine {
		return fmt.Errorf("limits need Docker Engine %d or newer, this is %q", minEngine, version)
	}
	return nil
}
