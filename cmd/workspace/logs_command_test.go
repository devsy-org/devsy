package workspace

import (
	"errors"
	"testing"

	clientpkg "github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type logsCommandClient struct {
	clientpkg.WorkspaceClient
}

func (logsCommandClient) AgentPath() string { return "/opt/devsy" }

func (logsCommandClient) Context() string { return testContext }

func (logsCommandClient) Workspace() string { return "attached" }

type interruptedAttachClient struct {
	logsCommandClient
	recorded string
}

func (c interruptedAttachClient) AgentInfo(
	options provider.CLIOptions,
) (string, *provider.AgentWorkspaceInfo, error) {
	if options.ContainerTunnel {
		return "", nil, errors.New("workspace has no saved container result")
	}
	return "", &provider.AgentWorkspaceInfo{LifecycleContainerID: c.recorded}, nil
}

func TestLogsContainerIDUsesRecordedAttachmentWithoutResult(t *testing.T) {
	id, err := logsContainerID(interruptedAttachClient{recorded: "recorded"})
	require.NoError(t, err)
	assert.Equal(t, "recorded", id)

	_, err = logsContainerID(interruptedAttachClient{})
	require.ErrorContains(t, err, "no saved container result")
}

func TestLogsAgentCommandNamesRecordedContainer(t *testing.T) {
	base := "/opt/devsy internal agent workspace logs --context " + testContext + " --id attached"
	assert.Equal(t, base, logsAgentCommand(logsCommandClient{}, ""))
	assert.Equal(t, base+" --container-id recorded",
		logsAgentCommand(logsCommandClient{}, "recorded"))
}
