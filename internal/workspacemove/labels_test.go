package workspacemove

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCarriedLabelsDropEarlierMoves(t *testing.T) {
	labels := map[string]string{
		"dev.containers.id": "abc",
		LabelMoveID:         "earlier-move",
		LabelMoveHelper:     "earlier-move",
		"app":               "notes",
	}
	assert.Equal(t, []string{"app", "dev.containers.id"}, carriedLabels(labels))
}

func TestSamePlatformRefusesAnotherProcessorType(t *testing.T) {
	require.NoError(t, samePlatform("laptop", "linux/x86_64", "server", "linux/x86_64"))
	err := samePlatform("laptop", "linux/aarch64", "server", "linux/x86_64")
	require.ErrorContains(t, err, "laptop is linux/aarch64 and server is linux/x86_64")
}

func TestSameDaemonIsRefused(t *testing.T) {
	require.NoError(t, sameDaemon("laptop", "aaa", "server", "bbb"))
	require.NoError(t, sameDaemon("laptop", "", "server", ""))
	require.ErrorContains(t, sameDaemon("laptop", "aaa", "server", "aaa"), "same Docker host")
}

func TestPlanRefusesAMountedFolderThatIsGone(t *testing.T) {
	builder := &planBuilder{journal: &Journal{}, opts: PlanOptions{Source: Host{Name: "laptop"}}}
	const project = "/home/me/project"
	mount := MountPlan{Source: project, Target: project}

	copied, err := builder.classifyBind("dev", mount, "missing")
	require.ErrorContains(t, err, "no longer exists on laptop")
	assert.False(t, copied)

	copied, err = builder.classifyBind("dev", mount, "other")
	require.NoError(t, err)
	assert.True(t, copied)
	assert.Equal(t, []string{project}, builder.files)

	copied, err = builder.classifyBind("dev", mount, "dir")
	require.NoError(t, err)
	assert.True(t, copied)
	assert.Len(t, builder.journal.Binds, 1)
}

func TestProcessesLeaveOutTheHeaderAndTheContainersMainProcess(t *testing.T) {
	top := []string{"PID COMMAND", "40 node server.js", "41 sh -c sleep", "42 claude"}
	require.Equal(t, []string{"40 node server.js", "42 claude"}, withoutMain(top, 41))
}
