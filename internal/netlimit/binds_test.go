package netlimit

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func bindFixture(t *testing.T) (parent, nested mount) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	child := filepath.Join(root, "nested")
	require.NoError(t, os.Mkdir(child, 0o700))
	return mount{Type: "bind", Source: root, RW: true}, mount{Type: "bind", Source: child}
}

func TestLimitRejectsNestedBindInOneContainer(t *testing.T) {
	parent, child := bindFixture(t)
	docker := &fakeDocker{version: engine}
	found := container{Mounts: []mount{parent, child}}
	r := request(t)
	docker.inspect = bindInspect(t, found)
	require.ErrorContains(t, Check(t.Context(), docker, r), "inside writable bind source")
	parent.RW = false
	found.Mounts[0] = parent
	docker.inspect = bindInspect(t, found)
	require.NoError(t, Check(t.Context(), docker, r))
}

func TestComposeLimitRejectsNestedBindAcrossServices(t *testing.T) {
	parent, child := bindFixture(t)
	app := composeTestMember("1", appService, "front", "app-alias")
	app.Mounts = []mount{parent}
	peer := composeTestMember("2", peerService, "back", "peer-alias")
	peer.Mounts = []mount{child}
	p := composePlan{state: &State{UID: "bind-fixture"}, members: []composeMember{app, peer}}
	err := p.prepare(t.Context(), nil)
	require.ErrorContains(t, err, "Compose service peer")
	require.ErrorContains(t, err, "inside writable bind source")
}

func TestComposeResumeRejectsReplacedBindBeforeStartingAnything(t *testing.T) {
	parent, child := bindFixture(t)
	d := &fakeDocker{}
	state := &State{UID: "bind-fixture"}
	app := composeTestMember("1", appService, state.Network(), "app-alias")
	app.Mounts = []mount{parent}
	app.State.Running = false
	peer := composeTestMember("2", peerService, state.Network(), "peer-alias")
	peer.Mounts = []mount{child}
	peer.State.Running = false
	current := ComposeContainers{
		project: Compose{Docker: d},
		found:   []container{app.container, peer.container},
	}
	require.NoError(t, os.Remove(child.Source))
	require.NoError(t, os.Symlink(t.TempDir(), child.Source))

	err := current.Start(t.Context(), app.ID)
	require.ErrorContains(t, err, "Compose service peer")
	require.ErrorContains(t, err, "resolves elsewhere")
	assert.Empty(t, d.calls)

	d.inspect = bindInspect(t, peer.container)
	require.ErrorContains(t, CheckStart(t.Context(), d, peer.ID), "resolves elsewhere")
}

func bindInspect(t *testing.T, containers ...container) string {
	t.Helper()
	data, err := json.Marshal(containers)
	require.NoError(t, err)
	return string(data)
}
