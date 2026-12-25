//go:build !windows

package docker

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/mount"
	"github.com/stretchr/testify/require"
)

func TestRealEgressWorkspaceImageVolumes(t *testing.T) {
	sidecar := realSidecarImage(t)
	h := newRealDocker(t)
	events := newRealEventServer(t)
	wait := events.waitReady
	if !h.nativeLinux(t) {
		// VM daemons cannot reach the host events socket. The real probe
		// still checks that the sidecar is reachable from the session network.
		wait = readyImmediately
	}
	p := h.egressProvider(t, wait)
	spec := h.egressSession(t, p, realPool(t), sidecar)
	spec.Image = h.buildVolumeImage(t, spec.Session)
	ln, release := realEgressSocket(t, spec)
	stop := events.serve(t, ln)

	ctx := t.Context()
	require.NoError(t, p.Spawn(ctx, spec))
	var verdicts []provider.PolicyVerdict
	err := p.Start(ctx, spec.Pool, spec.Session, provider.StartOptions{
		Policy: func(_ context.Context, v provider.PolicyVerdict) error {
			verdicts = append(verdicts, v)
			return nil
		},
	})
	t.Logf("policy verdicts: %v", verdicts)
	require.NoError(t, err)
	require.Equal(t, []provider.PolicyVerdict{{Result: provider.PolicyOK}}, verdicts)
	require.True(t, h.workspaceState(t, spec.Session).Running)
	t.Log("workspace running")
	h.assertWorkspaceProxyVariant(t, spec.Session)
	volumes := h.workspaceVolumes(t, spec.Session)

	stop()
	release()
	require.NoError(t, p.Reclaim(ctx, spec.Pool, spec.Session))
	remaining := strings.Fields(h.must(t, "volume", "ls", "--quiet"))
	for _, name := range volumes {
		require.NotContains(t, remaining, name)
	}
	t.Log("both workspace volume IDs absent from docker volume ls after Reclaim")
	h.requireClean(t)
}

func (h *realDocker) buildVolumeImage(t *testing.T, session string) string {
	t.Helper()
	dockerfile := "FROM " + testImage + "\nVOLUME /cache\nVOLUME /data\n" +
		"ENV Http_Proxy=http://image-default.test:9\nCMD [\"sleep\", \"300\"]\n"
	return h.buildWorkspaceImage(t, "devsy-pool-volume-test:"+session, dockerfile)
}

func (h *realDocker) buildWorkspaceImage(t *testing.T, tag, dockerfile string) string {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte(dockerfile), 0o600))
	_, err := h.run(t, 2*time.Minute, "build", "--tag", tag, dir)
	require.NoError(t, err)
	t.Cleanup(func() {
		if t.Failed() {
			h.purge(t)
		}
		_, err := h.run(t, time.Minute, nounImage, "rm", "--", tag)
		if err != nil {
			t.Errorf("remove workspace test image %s: %v", tag, err)
		}
	})
	return tag
}

func (h *realDocker) assertWorkspaceProxyVariant(t *testing.T, session string) {
	t.Helper()
	format := "{{range .Config.Env}}{{println .}}{{end}}"
	env := strings.Fields(h.must(t, nounContainer, verbInspect, flagFormat, format, "--",
		resourcePrefix+session+"-workspace"))
	var canonical, variant string
	for _, entry := range env {
		if value, ok := strings.CutPrefix(entry, "HTTP_PROXY="); ok {
			canonical = value
		}
		if value, ok := strings.CutPrefix(entry, "Http_Proxy="); ok {
			variant = value
		}
	}
	require.NotEmpty(t, canonical)
	require.NotEqual(t, "http://image-default.test:9", variant)
	require.Equal(t, canonical, variant)
	t.Logf("workspace Http_Proxy=%s", variant)
}

func (h *realDocker) workspaceVolumes(t *testing.T, session string) []string {
	t.Helper()
	mountJSON := h.must(t, nounContainer, verbInspect, flagFormat, "{{json .Mounts}}", "--",
		resourcePrefix+session+"-workspace")
	var mounts []container.MountPoint
	require.NoError(t, json.Unmarshal([]byte(mountJSON), &mounts))
	var names, targets []string
	listed := strings.Fields(h.must(t, "volume", "ls", "--quiet"))
	for _, m := range mounts {
		require.Equal(t, mount.TypeVolume, m.Type)
		require.True(t, validID(m.Name), "expected an anonymous volume, got %q", m.Name)
		require.Contains(t, listed, m.Name)
		names = append(names, m.Name)
		targets = append(targets, m.Destination)
		t.Logf("workspace volume %s: name=%s driver=%q mode=%q propagation=%q",
			m.Destination, m.Name, m.Driver, m.Mode, m.Propagation)
	}
	require.ElementsMatch(t, []string{"/cache", "/data"}, targets)
	require.NotEqual(t, names[0], names[1])
	return names
}
