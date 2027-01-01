package tunnel

import (
	"slices"
	"strings"
	"testing"

	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/google/shlex"
	"github.com/stretchr/testify/require"
)

func TestBuildSSHServerCommandAddsSuOnlyForUnprivilegedTarget(t *testing.T) {
	base := ServerCommandOptions{Agent: provider.ProviderAgentConfig{}, Workdir: "/workspaces/app"}

	root := BuildSSHServerCommand(base)
	require.False(t, strings.HasPrefix(root, "su "))
	require.Contains(
		t,
		root,
		"internal ssh-server --track-activity --stdio --workdir /workspaces/app",
	)

	asRoot := base
	asRoot.User = "root"
	require.Equal(t, root, BuildSSHServerCommand(asRoot), "root is never switched")

	dev := base
	dev.User = "dev"
	got := BuildSSHServerCommand(dev)
	require.True(t, strings.HasPrefix(got, "su -c "), got)
	require.True(t, strings.HasSuffix(got, " dev"), got)
	require.Equal(t, 1, strings.Count(got, "su -c"), "exactly one privilege transition")
}

func TestBuildSSHServerCommandCarriesIdentityGuardAndQuotes(t *testing.T) {
	cmd := BuildSSHServerCommand(ServerCommandOptions{
		Workdir: "/work space/$(touch x)",
		User:    "dev",
		Require: &RequiredIdentity{UID: 1000, GID: 1001},
	})
	require.Contains(t, cmd, "--require-uid=1000")
	require.Contains(t, cmd, "--require-gid=1001")

	// Decode both quoting layers: the workdir must reach the server as one
	// literal argument, so a lost quote cannot go unnoticed.
	outer, err := shlex.Split(cmd)
	require.NoError(t, err)
	require.Len(t, outer, 4, cmd)
	require.Equal(t, []string{"su", "-c"}, outer[:2])
	require.Equal(t, "dev", outer[3])
	inner, err := shlex.Split(outer[2])
	require.NoError(t, err)
	i := slices.Index(inner, "--workdir")
	require.GreaterOrEqual(t, i, 0, inner)
	require.Equal(t, "/work space/$(touch x)", inner[i+1])
}

func TestBuildSSHServerCommandUntrackedDoesNotRecordActivity(t *testing.T) {
	cmd := BuildSSHServerCommand(ServerCommandOptions{Workdir: "/w", Untracked: true})
	require.Contains(t, cmd, "internal ssh-server --stdio --workdir /w")
	require.NotContains(t, cmd, "--track-activity")
}
