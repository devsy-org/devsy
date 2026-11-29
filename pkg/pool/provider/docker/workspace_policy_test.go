package docker

import (
	"net/netip"
	"slices"
	"testing"

	"github.com/devsy-org/devsy/pkg/pool/provider"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/mount"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/go-connections/nat"
	"github.com/stretchr/testify/require"
)

const (
	namespaceHost = "host"
	mountPath     = "/cache"
)

func TestWorkspacePolicyAllowlist(t *testing.T) {
	for _, tc := range slices.Concat(workspaceSecurityCases(), workspaceAttachmentCases(), workspaceConfigCases()) {
		t.Run(tc.name, func(t *testing.T) {
			got, want := goodWorkspacePolicy()
			require.Empty(t, workspaceViolations(got, want))
			tc.edit(&got)
			require.Equal(t, []string{tc.name}, workspaceViolations(got, want))
		})
	}
}

type workspaceCase struct {
	name string
	edit func(*container.InspectResponse)
}

func workspaceSecurityCases() []workspaceCase {
	return []workspaceCase{
		{"State", func(c *container.InspectResponse) { c.State.Running = true }},
		{
			"NetworkMode",
			func(c *container.InspectResponse) { c.HostConfig.NetworkMode = namespaceHost },
		},
		{"Networks", func(c *container.InspectResponse) {
			c.NetworkSettings.Networks["bridge"] = &network.EndpointSettings{}
		}},
		{
			"Mounts",
			func(c *container.InspectResponse) { c.Mounts = []container.MountPoint{{Destination: mountPath}} },
		},
		{"Privileged", func(c *container.InspectResponse) { c.HostConfig.Privileged = true }},
		{
			"CapAdd",
			func(c *container.InspectResponse) { c.HostConfig.CapAdd = []string{"NET_ADMIN"} },
		},
		{"CapDrop", func(c *container.InspectResponse) { c.HostConfig.CapDrop = nil }},
		{"SecurityOpt", func(c *container.InspectResponse) {
			c.HostConfig.SecurityOpt = append(c.HostConfig.SecurityOpt, "seccomp=unconfined")
		}},
		{"PidMode", func(c *container.InspectResponse) { c.HostConfig.PidMode = namespaceHost }},
		{"IpcMode", func(c *container.InspectResponse) { c.HostConfig.IpcMode = namespaceHost }},
		{"UTSMode", func(c *container.InspectResponse) { c.HostConfig.UTSMode = namespaceHost }},
		{
			"CgroupnsMode",
			func(c *container.InspectResponse) { c.HostConfig.CgroupnsMode = namespaceHost },
		},
		{
			"UsernsMode",
			func(c *container.InspectResponse) { c.HostConfig.UsernsMode = namespaceHost },
		},
		{
			"Devices",
			func(c *container.InspectResponse) { c.HostConfig.Devices = []container.DeviceMapping{{}} },
		},
		{"DeviceRequests", func(c *container.InspectResponse) {
			c.HostConfig.DeviceRequests = []container.DeviceRequest{{}}
		}},
	}
}

func workspaceAttachmentCases() []workspaceCase {
	return []workspaceCase{
		{
			"DeviceCgroupRules",
			func(c *container.InspectResponse) { c.HostConfig.DeviceCgroupRules = []string{"a *:* rwm"} },
		},
		{"Sysctls", func(c *container.InspectResponse) {
			c.HostConfig.Sysctls = map[string]string{"net.ipv4.ip_forward": "1"}
		}},
		{"PortBindings", func(c *container.InspectResponse) {
			c.HostConfig.PortBindings = nat.PortMap{"80/tcp": {{HostPort: "80"}}}
		}},
		{
			"PublishAllPorts",
			func(c *container.InspectResponse) { c.HostConfig.PublishAllPorts = true },
		},
		{
			"HostConfig.Mounts",
			func(c *container.InspectResponse) { c.HostConfig.Mounts = []mount.Mount{{Target: mountPath}} },
		},
		{
			"Tmpfs",
			func(c *container.InspectResponse) { c.HostConfig.Tmpfs = map[string]string{mountPath: "rw"} },
		},
		{
			"Binds",
			func(c *container.InspectResponse) { c.HostConfig.Binds = []string{"/foo:/bar"} },
		},
		{
			"VolumesFrom",
			func(c *container.InspectResponse) { c.HostConfig.VolumesFrom = []string{"other"} },
		},
		{
			"ExtraHosts",
			func(c *container.InspectResponse) { c.HostConfig.ExtraHosts = []string{"other:127.0.0.1"} },
		},
		{"DNS", func(c *container.InspectResponse) { c.HostConfig.DNS = []string{"1.1.1.1"} }},
		{
			"DNSOptions",
			func(c *container.InspectResponse) { c.HostConfig.DNSOptions = []string{"rotate"} },
		},
		{
			"DNSSearch",
			func(c *container.InspectResponse) { c.HostConfig.DNSSearch = []string{"example.org"} },
		},
	}
}

func workspaceConfigCases() []workspaceCase {
	return []workspaceCase{
		{
			"Volumes",
			func(c *container.InspectResponse) { c.Config.Volumes = map[string]struct{}{mountPath: {}} },
		},
		{
			"Labels",
			func(c *container.InspectResponse) { delete(c.Config.Labels, provider.LabelRoot) },
		},
		{
			"Env",
			func(c *container.InspectResponse) { c.Config.Env[0] = "HTTP_PROXY=http://wrong:3128" },
		},
		{"Healthcheck", func(c *container.InspectResponse) { c.Config.Healthcheck = nil }},
		{"Entrypoint", func(c *container.InspectResponse) { c.Config.Entrypoint = nil }},
		{"Cmd", func(c *container.InspectResponse) { c.Config.Cmd = nil }},
	}
}

func TestWorkspacePolicyRejectsUnexpectedSecurityOption(t *testing.T) {
	for _, opts := range [][]string{nil, {noPrivileges, "apparmor=unconfined"}, {noPrivileges, "label=disable"}} {
		got, want := goodWorkspacePolicy()
		got.HostConfig.SecurityOpt = opts
		require.Equal(t, []string{"SecurityOpt"}, workspaceViolations(got, want))
	}
}

func TestWorkspacePolicyRejectsDifferentEndpointID(t *testing.T) {
	got, want := goodWorkspacePolicy()
	got.NetworkSettings.Networks[want.network.info.Name].NetworkID = "another"
	require.Equal(t, []string{"Networks"}, workspaceViolations(got, want))
}

func TestWorkspacePolicyRejectsProxyOverride(t *testing.T) {
	for _, extra := range []string{"HTTP_PROXY=http://duplicate", "ALL_PROXY=http://override"} {
		got, want := goodWorkspacePolicy()
		got.Config.Env = append(got.Config.Env, extra)
		require.Equal(t, []string{"Env"}, workspaceViolations(got, want))
	}
}

func goodWorkspacePolicy() (container.InspectResponse, workspacePolicy) {
	spec := provider.Spec{Pool: "example", Session: "p-example-abcdefghij"}
	n := netInfo{ID: egressTestNetwork, Name: resourcePrefix + spec.Session}
	addr := netip.MustParseAddr("10.0.0.2")
	image := &container.Config{
		Entrypoint: []string{"sh"}, Cmd: []string{"entrypoint"},
		Healthcheck: &container.HealthConfig{Test: []string{"CMD", "/bin/true"}},
		Labels:      map[string]string{"image.description": "fixture"},
	}
	labels := map[string]string{
		provider.LabelPool:    spec.Pool,
		provider.LabelSession: spec.Session,
		provider.LabelRoot:    testRoot,
		provider.LabelRole:    kindWorkspace,
		enforcedLabel:         egressEnabled,
		"image.description":   "fixture",
	}
	return container.InspectResponse{
		ContainerJSONBase: &container.ContainerJSONBase{
			State: &container.State{Status: container.StateCreated},
			HostConfig: &container.HostConfig{
				NetworkMode: container.NetworkMode(n.ID), CapDrop: []string{"CAP_NET_RAW"},
				SecurityOpt: []string{noPrivileges}, IpcMode: "private", CgroupnsMode: "private",
			},
		},
		NetworkSettings: &container.NetworkSettings{
			Networks: map[string]*network.EndpointSettings{n.Name: {NetworkID: n.ID}},
		},
		Config: &container.Config{
			Labels:      labels,
			Env:         append(workspaceProxyEnv(addr)[:6:6], "PATH=/bin"),
			Healthcheck: image.Healthcheck,
			Entrypoint:  slices.Clone(image.Entrypoint),
			Cmd:         slices.Clone(image.Cmd),
		},
	}, workspacePolicy{spec: spec, network: workspaceNetwork{id: n.ID, addr: addr, info: n}, root: testRoot, image: image}
}
