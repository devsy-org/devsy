package docker

import (
	"context"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/devsy-org/devsy/internal/pool/poolconfig"
	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/mount"
)

type workspacePolicy struct {
	spec           provider.Spec
	network        workspaceNetwork
	root           string
	image          *container.Config
	imageID        string
	defaultRuntime string
}

type verifiedWorkspace struct {
	id     string
	policy workspacePolicy
}

func (p *Provider) verifyWorkspace(
	ctx context.Context,
	id string,
	want workspacePolicy,
) (verifiedWorkspace, error) {
	got, err := p.inspectContainer(ctx, id)
	if err != nil {
		return verifiedWorkspace{}, inspectPolicyError(ctx, "ContainerInspect")
	}
	if fields := workspaceViolations(got, want); len(fields) != 0 {
		return verifiedWorkspace{}, workspacePolicyError{fields}
	}
	return verifiedWorkspace{id: id, policy: want}, nil
}

func (p *Provider) loadWorkspacePolicy(
	ctx context.Context, want workspacePolicy,
) (workspacePolicy, error) {
	rawID, err := p.docker.Run(
		ctx,
		nounImage,
		verbImageInspect,
		flagFormat,
		"{{.Id}}",
		"--",
		want.spec.Image,
	)
	if err != nil {
		return want, inspectPolicyError(ctx, "Image")
	}
	want.imageID = strings.TrimSpace(string(rawID))
	if !validImageID(want.imageID) {
		return want, workspacePolicyError{[]string{"Image"}}
	}
	args := []string{
		nounImage,
		verbImageInspect,
		flagFormat,
		"{{json .Config}}",
		"--",
		want.imageID,
	}
	if err := p.inspectJSON(ctx, args, &want.image); err != nil || want.image == nil {
		return want, inspectPolicyError(ctx, "ImageConfig")
	}
	raw, err := p.docker.Run(ctx, "info", flagFormat, "{{.DefaultRuntime}}")
	if err != nil {
		return want, inspectPolicyError(ctx, "Runtime")
	}
	want.defaultRuntime = strings.TrimSpace(string(raw))
	return want, nil
}

func inspectPolicyError(ctx context.Context, field string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return workspacePolicyError{[]string{field}}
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
		{"Mounts", imageVolumeMounts(got.Mounts, want.image.Volumes)},
		{"Image", got.Image == want.imageID},
	}
	checks = append(checks, securityChecks(got.HostConfig)...)
	checks = append(checks, resourceChecks(got.HostConfig, want.spec.Limits)...)
	checks = append(checks, attachmentChecks(got.HostConfig)...)
	checks = append(checks, runtimeChecks(got.HostConfig, want.defaultRuntime)...)
	checks = append(checks, configChecks(got.Config, want)...)
	for _, field := range checks {
		if !field.valid {
			violations = append(violations, field.name)
		}
	}
	return violations
}

func resourceChecks(h *container.HostConfig, limits poolconfig.ResourceLimits) []fieldCheck {
	l := limits.WithDefaults()
	return []fieldCheck{
		{"Memory", h.Memory == l.MemoryBytes},
		{"MemorySwap", h.MemorySwap == l.MemoryBytes},
		{"PidsLimit", h.PidsLimit != nil && *h.PidsLimit == l.Pids},
		{"NanoCpus", h.NanoCPUs == l.NanoCPUs},
	}
}

func imageVolumeMounts(mounts []container.MountPoint, declared map[string]struct{}) bool {
	if len(mounts) != len(declared) {
		return false
	}
	seen := make(map[string]bool, len(mounts))
	for _, m := range mounts {
		if _, expected := declared[m.Destination]; !expected || seen[m.Destination] ||
			!anonymousVolume(m) {
			return false
		}
		seen[m.Destination] = true
	}
	return true
}

func anonymousVolume(m container.MountPoint) bool {
	return m.Type == mount.TypeVolume && validID(m.Name) &&
		(m.Driver == "" || m.Driver == "local") && m.RW &&
		(m.Mode == "" || m.Mode == "rw") && m.Propagation == ""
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

func runtimeChecks(h *container.HostConfig, defaultRuntime string) []fieldCheck {
	return []fieldCheck{
		{"RestartPolicy", restartDisabled(h.RestartPolicy)},
		{"Runtime", h.Runtime == "" || h.Runtime == defaultRuntime},
		{"Links", len(h.Links) == 0},
		{"Ulimits", len(h.Ulimits) == 0},
		{"CgroupParent", h.CgroupParent == ""},
		{"GroupAdd", len(h.GroupAdd) == 0},
		{"Init", h.Init == nil || !*h.Init},
	}
}

func restartDisabled(r container.RestartPolicy) bool {
	return (r.Name == "" || r.Name == "no") && r.MaximumRetryCount == 0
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
		{"Volumes", maps.Equal(got.Volumes, want.image.Volumes)},
		{"User", got.User == want.image.User},
		{
			"Env",
			expectedProxyEnv(got.Env, workspaceImageProxyEnv(want.network.addr, want.image.Env)),
		},
		{"Healthcheck", reflect.DeepEqual(got.Healthcheck, want.image.Healthcheck)},
		{"Entrypoint", slices.Equal(got.Entrypoint, want.image.Entrypoint)},
		{"Cmd", slices.Equal(got.Cmd, want.image.Cmd)},
	}
}

func expectedProxyEnv(got, expected []string) bool {
	pending := make(map[string]string, len(expected))
	for _, env := range expected {
		key, _, _ := strings.Cut(env, "=")
		pending[key] = env
	}
	// Only image-declared variants are allowed, with the same value as their canonical key.
	for _, env := range got {
		key, _, _ := strings.Cut(env, "=")
		if !isProxyEnv(key) {
			continue
		}
		want, ok := pending[key]
		if !ok || !proxyValueMatches(env, want, strings.Contains(want, "=")) {
			return false
		}
		delete(pending, key)
	}
	for _, env := range pending {
		if strings.Contains(env, "=") {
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
