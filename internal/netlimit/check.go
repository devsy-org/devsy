package netlimit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/devsy-org/devsy/internal/pool/egress"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
)

const minEngine = 28

type container struct {
	ID              string
	Name            string
	State           containerState
	HostConfig      hostConfig
	Config          containerConfig
	Mounts          []mount
	NetworkSettings networkSettings
}

type hostConfig struct {
	Privileged        bool
	NetworkMode       string
	PidMode           string
	CapAdd            []string
	Devices           []any
	DeviceRequests    []any
	DeviceCgroupRules []string
	PortBindings      map[string][]json.RawMessage
	PublishAllPorts   bool
	MaskedPaths       []string
}

type containerState struct {
	Running bool
}

type containerConfig struct {
	Env      []string
	Labels   map[string]string
	Hostname string
}

type mount struct {
	Type        string
	Source      string
	Destination string
	RW          bool
}

type networkSettings struct {
	Networks endpoints
}

var escapeCapabilities = []string{
	"ALL", "NET_ADMIN", "SYS_ADMIN", "SYS_MODULE", "SYS_RAWIO", "BPF", "DAC_READ_SEARCH",
}

func IsLimitNetwork(name string) bool {
	return strings.HasPrefix(name, limitNetworkPrefix)
}

func HasLimitNetwork(details *config.ContainerDetails) bool {
	if details.NetworkSettings != nil {
		for name := range details.NetworkSettings.Networks {
			if IsLimitNetwork(name) {
				return true
			}
		}
	}
	return false
}

func (c *container) limitNetwork() string {
	for name := range c.NetworkSettings.Networks {
		if IsLimitNetwork(name) {
			return name
		}
	}
	return ""
}

func CheckStart(ctx context.Context, d Docker, id string) error {
	found, err := inspect(ctx, d, id)
	if err != nil {
		return err
	}
	return found.safe(ctx, d)
}

// safe refuses a container that could get around a limit.
func (c *container) safe(ctx context.Context, d Docker) error {
	files := filesOf(d)
	sockets, err := files.sockets(ctx)
	if err != nil {
		return fmt.Errorf("find this computer's container sockets: %w", err)
	}
	return errors.Join(c.escapes(sockets...), c.checkOwnBinds(ctx, files))
}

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

func (c *container) escapes(known ...string) error {
	reasons := slices.Concat(
		c.HostConfig.sharing(), c.HostConfig.permissions(), c.sockets(known))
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
	if strings.HasPrefix(h.PidMode, "container:") {
		reasons = append(reasons, "it shares another container's processes")
	}
	if len(h.Devices)+len(h.DeviceRequests)+len(h.DeviceCgroupRules) > 0 {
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
	if h.MaskedPaths != nil && len(h.MaskedPaths) == 0 {
		reasons = append(reasons,
			"it can change this computer's kernel settings (systempaths=unconfined)")
	}
	return reasons
}

func (c *container) sockets(known []string) []string {
	for _, m := range c.Mounts {
		if exposesSocket(m.Source, known...) || isRuntimeSocket(m.Destination) {
			return []string{"it can control Docker through " + m.Destination}
		}
	}
	return nil
}

func isRuntimeSocket(name string) bool {
	return strings.HasSuffix(name, "docker.sock") || strings.HasSuffix(name, "containerd.sock") ||
		strings.HasSuffix(name, "podman.sock") || name == "/var/run" || name == "/run"
}

func exposesSocket(source string, known ...string) bool {
	if source == "" {
		return false
	}
	clean := path.Clean(filepath.ToSlash(source))
	if isRuntimeSocket(clean) {
		return true
	}
	parent := path.Dir(clean)
	if isUserRuntimeRoot(parent) ||
		(path.Base(clean) == "podman" && isUserRuntimeRoot(path.Dir(parent))) {
		return true
	}
	prefix := strings.TrimSuffix(clean, "/") + "/"
	return slices.ContainsFunc(append(runtimeSockets(), known...), func(socket string) bool {
		return strings.HasPrefix(socket, prefix)
	})
}

func isUserRuntimeRoot(name string) bool {
	return name == "/run/user" || name == "/var/run/user"
}

func runtimeSockets() []string {
	return []string{
		"/var/run/docker.sock", "/run/docker.sock", "/run/user/0/docker.sock",
		"/var/run/user/0/docker.sock", "/run/containerd/containerd.sock",
		"/var/run/containerd/containerd.sock", "/run/podman/podman.sock",
		"/var/run/podman/podman.sock",
	}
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

const (
	readLimit   = 1 << 20
	readTimeout = 30 * time.Second
)

var readEnvironments = "command -v find >/dev/null && command -v head >/dev/null || exit 127; " +
	"find -L /etc/environment /run/secrets /run/devsy/secrets-env -type f -exec cat {} + " +
	"2>/dev/null | head -c " + strconv.Itoa(readLimit+1) + "; true"

func readable(ctx context.Context, d Docker, id string, routes []egress.Route) error {
	if len(routes) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, readTimeout)
	defer cancel()
	found, err := d.Run(ctx, nil, "exec", "--user", "0", id, "sh", "-c", readEnvironments)
	if err != nil {
		return fmt.Errorf("look for keys the workspace already has: %w", err)
	}
	if len(found) > readLimit {
		return errors.New("the workspace has too much in its secret files to check for keys")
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
