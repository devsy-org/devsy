package docker

import (
	"context"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/devsy-org/devsy/pkg/pool/provider"
	"github.com/docker/docker/api/types/container"
)

type workspacePolicy struct {
	spec    provider.Spec
	network workspaceNetwork
	root    string
	image   *container.Config
}

func (p *Provider) inspectWorkspacePolicy(
	ctx context.Context,
	id string,
	want workspacePolicy,
) ([]string, error) {
	got, err := p.inspectContainer(ctx, id)
	if err != nil {
		return []string{"ContainerInspect"}, ctx.Err()
	}
	if !validImageID(got.Image) {
		return []string{"Image"}, nil
	}
	var config *container.Config
	args := []string{nounImage, verbImageInspect, flagFormat, "{{json .Config}}", "--", got.Image}
	if err := p.inspectJSON(ctx, args, &config); err != nil {
		return []string{"ImageConfig"}, ctx.Err()
	}
	want.image = config
	return workspaceViolations(got, want), nil
}

type fieldCheck struct {
	name  string
	valid bool
}

func workspaceViolations(got container.InspectResponse, want workspacePolicy) []string {
	if got.ContainerJSONBase == nil || got.HostConfig == nil || got.Config == nil ||
		want.image == nil {
		return []string{"ContainerConfig"}
	}
	var violations []string
	checks := []fieldCheck{
		{"State", notStarted(got.State)},
		{"NetworkMode", string(got.HostConfig.NetworkMode) == want.network.id},
		{"Networks", onlySessionNetwork(got.NetworkSettings, want.network.info)},
		{"Mounts", len(got.Mounts) == 0},
	}
	checks = append(checks, securityChecks(got.HostConfig)...)
	checks = append(checks, attachmentChecks(got.HostConfig)...)
	checks = append(checks, configChecks(got.Config, want)...)
	for _, field := range checks {
		if !field.valid {
			violations = append(violations, field.name)
		}
	}
	return violations
}

func notStarted(state *container.State) bool {
	return state != nil && state.Status == container.StateCreated && !state.Running
}

func onlySessionNetwork(got *container.NetworkSettings, want netInfo) bool {
	if got == nil || len(got.Networks) != 1 {
		return false
	}
	endpoint := got.Networks[want.Name]
	// Before start Docker may not have assigned the endpoint ID yet.
	return endpoint != nil && (endpoint.NetworkID == want.ID || endpoint.NetworkID == "")
}

func securityChecks(h *container.HostConfig) []fieldCheck {
	return []fieldCheck{
		{"Privileged", !h.Privileged},
		{"CapAdd", len(h.CapAdd) == 0},
		{"CapDrop", slices.ContainsFunc(h.CapDrop, dropsRaw)},
		{"SecurityOpt", slices.Equal(h.SecurityOpt, []string{noPrivileges})},
		{"PidMode", h.PidMode == ""},
		{"IpcMode", slices.Contains([]string{"", "private", "shareable"}, string(h.IpcMode))},
		{"UTSMode", h.UTSMode == ""},
		{"CgroupnsMode", slices.Contains([]string{"", "private"}, string(h.CgroupnsMode))},
		{"UsernsMode", h.UsernsMode == ""},
	}
}

func dropsRaw(capability string) bool {
	return strings.TrimPrefix(capability, "CAP_") == "NET_RAW"
}

func attachmentChecks(h *container.HostConfig) []fieldCheck {
	return []fieldCheck{
		{"Devices", len(h.Devices) == 0},
		{"DeviceRequests", len(h.DeviceRequests) == 0},
		{"DeviceCgroupRules", len(h.DeviceCgroupRules) == 0},
		{"Sysctls", len(h.Sysctls) == 0},
		{"PortBindings", len(h.PortBindings) == 0},
		{"PublishAllPorts", !h.PublishAllPorts},
		{"HostConfig.Mounts", len(h.Mounts) == 0},
		{"Tmpfs", len(h.Tmpfs) == 0},
		{"Binds", len(h.Binds) == 0},
		{"VolumesFrom", len(h.VolumesFrom) == 0},
		{"ExtraHosts", len(h.ExtraHosts) == 0},
		{"DNS", len(h.DNS) == 0},
		{"DNSOptions", len(h.DNSOptions) == 0},
		{"DNSSearch", len(h.DNSSearch) == 0},
	}
}

func configChecks(got *container.Config, want workspacePolicy) []fieldCheck {
	labels := make(map[string]string)
	maps.Copy(labels, want.image.Labels)
	for _, flag := range labelArgs(want.spec, want.root) {
		key, value, ok := strings.Cut(flag, "=")
		if ok {
			labels[key] = value
		}
	}
	labels[provider.LabelRole] = kindWorkspace
	labels[enforcedLabel] = egressEnabled
	return []fieldCheck{
		{"Labels", maps.Equal(got.Labels, labels)},
		{"Volumes", len(got.Volumes) == 0},
		{"Env", expectedProxyEnv(got.Env, workspaceProxyEnv(want.network.addr))},
		{"Healthcheck", reflect.DeepEqual(got.Healthcheck, want.image.Healthcheck)},
		{"Entrypoint", slices.Equal(got.Entrypoint, want.image.Entrypoint)},
		{"Cmd", slices.Equal(got.Cmd, want.image.Cmd)},
	}
}

func expectedProxyEnv(got, expected []string) bool {
	seen := make(map[string]string, len(got))
	for _, env := range got {
		key, _, _ := strings.Cut(env, "=")
		if _, exists := seen[key]; exists && isProxyEnv(key) {
			return false
		}
		seen[key] = env
	}
	for _, env := range expected {
		key, _, required := strings.Cut(env, "=")
		if !proxyValueMatches(seen[key], env, required) {
			return false
		}
	}
	return true
}

func proxyValueMatches(got, want string, required bool) bool {
	if required {
		return got == want
	}
	return !strings.Contains(got, "=")
}

func isProxyEnv(key string) bool {
	return slices.ContainsFunc(
		sidecarProxyVars,
		func(name string) bool { return strings.EqualFold(key, name) },
	)
}
