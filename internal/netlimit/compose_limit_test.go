package netlimit

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/devsy-org/devsy/internal/atomicfile"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	appService  = "app"
	peerService = "peer"
	sharedAlias = "shared"
)

func composeTestMember(id, service, network, alias string) composeMember {
	found := container{
		ID:    id,
		Name:  "/dvtest-" + id,
		State: containerState{Running: true},
		Config: containerConfig{
			Labels: map[string]string{config.ComposeServiceLabel: service},
		},
		NetworkSettings: networkSettings{Networks: endpoints{network: {Aliases: []string{alias}}}},
	}
	return composeMember{container: found}
}

type remainingServices struct {
	fakeDocker
	ids string
}

func (d *remainingServices) Run(
	ctx context.Context,
	stdin io.Reader,
	args ...string,
) ([]byte, error) {
	if args[0] == "ps" && args[len(args)-1] == "--all" && d.ids != "" {
		return []byte(d.ids), nil
	}
	return d.fakeDocker.Run(ctx, stdin, args...)
}

func TestComposeRequiresEmptyProjectBeforeProxyCleanup(t *testing.T) {
	d := &remainingServices{ids: "stopped-service\n"}
	project := Compose{Docker: d, Project: "shared"}
	require.ErrorContains(t, project.RequireEmpty(t.Context()), "still has containers")
	d.ids = ""
	d.failOn = "ps"
	require.ErrorContains(t, project.RequireEmpty(t.Context()), "docker failed")
	d.failOn = ""
	require.NoError(t, project.RequireEmpty(t.Context()))
}

func TestComposeRemovalRequiresVolumeInventoryOnlyWhenRequested(t *testing.T) {
	d := &fakeDocker{failOn: "volume ls"}
	project := Compose{Docker: d, Project: "inventory"}
	remove := ComposeDeleteOptions{RemoveVolumes: true}
	require.NoError(t, project.CheckRemoval(t.Context(), ComposeDeleteOptions{}))
	require.ErrorContains(t, project.CheckRemoval(t.Context(), remove), "docker failed")
	d.failOn = ""
	require.NoError(t, project.CheckRemoval(t.Context(), remove))
}

func TestComposeUpdatesProxyAfterLimitRecordSyncFails(t *testing.T) {
	t.Setenv("DEVSY_HOME", t.TempDir())
	config.ResetPathManager()
	t.Cleanup(config.ResetPathManager)
	record := Record{Context: "default", Workspace: "shop"}
	path, err := statePath(record.Context, record.Workspace)
	require.NoError(t, err)
	dir := filepath.Dir(path)
	require.NoError(t, os.MkdirAll(filepath.Dir(dir), 0o700))
	require.NoError(t, os.Mkdir(dir, 0o300))
	t.Cleanup(func() {
		_ = os.Remove(path)
		require.NoError(t, os.Remove(dir))
	})
	previous := &State{UID: record.Workspace}
	data, err := json.Marshal(previous)
	require.NoError(t, err)
	syncErr := atomicfile.Write(path, data, 0o600)
	if syncErr == nil {
		t.Skip("directory sync succeeds without read permission")
	}
	require.ErrorIs(t, syncErr, os.ErrPermission)

	allow, err := ParseHosts([]string{"example.com"})
	require.NoError(t, err)
	next := &State{UID: previous.UID, Allow: allow}
	d := &fakeDocker{}
	project := Compose{Docker: d, Record: record}
	p := composePlan{Compose: project, state: next}

	require.NoError(t, p.apply(t.Context(), Request{State: next, Image: "sha256:abc"}, previous))

	saved, err := Load(record.Context, record.Workspace)
	require.NoError(t, err)
	require.NotNil(t, saved)
	assert.Equal(t, allow, saved.Allow)
	assert.Contains(t, d.calls, "rename "+next.Sidecar()+nextSuffix+" "+next.Sidecar())
}

func TestComposeRefusesAmbiguousAliases(t *testing.T) {
	p := composePlan{state: &State{UID: "dvtest"}, members: []composeMember{
		composeTestMember("1", appService, "front", "Shared"),
		composeTestMember("2", peerService, "back", "shared."),
	}}

	err := p.prepare(t.Context(), nil)
	require.ErrorContains(t, err, `alias "shared"`)
	require.ErrorContains(t, err, "app and peer on different networks")
}

func TestComposeAllowsReplicasWithSharedNames(t *testing.T) {
	p := composePlan{state: &State{UID: "dvtest"}, members: []composeMember{
		composeTestMember("1", appService, "front", sharedAlias),
		composeTestMember("2", appService, "back", sharedAlias),
	}}

	require.NoError(t, p.prepare(t.Context(), nil))
	for _, member := range p.members {
		assert.Subset(t, member.aliases, []string{appService, sharedAlias})
	}
}

func TestComposeChecksUnsafeSiblingServices(t *testing.T) {
	const (
		privileged = "privileged"
		netAdmin   = "NET_ADMIN"
	)
	cases := []struct {
		name      string
		message   string
		configure func(*composeMember)
	}{
		{privileged, privileged, func(m *composeMember) { m.HostConfig.Privileged = true }},
		{
			"network",
			"shares another network",
			func(m *composeMember) { m.HostConfig.NetworkMode = "container:1" },
		},
		{
			"pid",
			"shares another container's processes",
			func(m *composeMember) { m.HostConfig.PidMode = "container:1" },
		},
		{
			"device",
			"devices from this computer",
			func(m *composeMember) { m.HostConfig.DeviceRequests = []any{nil} },
		},
		{
			"capability",
			netAdmin,
			func(m *composeMember) { m.HostConfig.CapAdd = []string{netAdmin} },
		},
		{
			"socket",
			"control Docker",
			func(m *composeMember) { m.Mounts = []mount{{Destination: "/var/run/docker.sock"}} },
		},
		{
			"key in env",
			"already has",
			func(m *composeMember) { m.Config.Env = []string{"KEY=" + testValue} },
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app := composeTestMember("1", appService, "front", "app-alias")
			peer := composeTestMember("2", peerService, "back", "peer-alias")
			tc.configure(&peer)
			r := request(t)
			project := Compose{Docker: &fakeDocker{}}
			p := composePlan{Compose: project, state: r.State, members: []composeMember{app, peer}}

			err := p.prepare(t.Context(), r.Routes)
			require.ErrorContains(t, err, "Compose service peer (dvtest-2)")
			require.ErrorContains(t, err, tc.message)
			assert.NotContains(t, err.Error(), testValue)
		})
	}
}

type siblingSecretDocker struct {
	fakeDocker
}

func (d *siblingSecretDocker) Run(
	ctx context.Context,
	stdin io.Reader,
	args ...string,
) ([]byte, error) {
	if args[0] == "exec" && args[3] != "2" {
		return nil, nil
	}
	return d.fakeDocker.Run(ctx, stdin, args...)
}

func TestComposeChecksSiblingSecretFiles(t *testing.T) {
	r := request(t)
	d := &siblingSecretDocker{}
	d.environ = testValue
	project := Compose{Docker: d}
	p := composePlan{Compose: project, state: r.State, members: []composeMember{
		composeTestMember("1", appService, "front", "app-alias"),
		composeTestMember("2", peerService, "back", "peer-alias"),
	}}

	err := p.prepare(t.Context(), r.Routes)
	require.ErrorContains(t, err, "Compose service peer (dvtest-2)")
	require.ErrorContains(t, err, "as a secret")
	assert.NotContains(t, err.Error(), testValue)
}
