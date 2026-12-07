package tunnel

import (
	"strings"
	"testing"

	"github.com/devsy-org/devsy/pkg/provider"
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
	require.NotContains(t, cmd, " $(touch x)", "the workdir must stay quoted")
	require.Contains(t, cmd, "touch x)")
}
