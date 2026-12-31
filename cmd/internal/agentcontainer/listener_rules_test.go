package agentcontainer

import (
	"context"
	"os/exec"
	"runtime"
	"testing"

	"github.com/devsy-org/devsy/internal/agent/tunnel"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
)

type capturePortClient struct {
	tunnel.TunnelClient
	request *tunnel.ForwardPortRequest
}

func (c *capturePortClient) ForwardPort(
	_ context.Context,
	request *tunnel.ForwardPortRequest,
	_ ...grpc.CallOption,
) (*tunnel.ForwardPortResponse, error) {
	c.request = request
	return &tunnel.ForwardPortResponse{}, nil
}

func TestListenerRuleHandoff(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux process command lines")
	}
	process := exec.CommandContext(t.Context(), "sleep", "60")
	process.Args[0] = "/workspace/api.js"
	require.NoError(t, process.Start())
	t.Cleanup(func() {
		_ = process.Process.Kill()
		_ = process.Wait()
	})
	const pattern = `/api[.]js 60$`
	resolve := listenerResolver(config.NewPortRules(map[string]config.PortAttribute{
		pattern:    {Label: "test app", Protocol: "https"},
		`api[.]js`: {OnAutoForward: config.AutoForwardIgnore},
		"9001":     {Label: "number"},
	}, &config.PortAttribute{Label: "unknown"}))
	require.Equal(t, "number", resolve("9001", process.Process.Pid).Label)
	require.Equal(t, "unknown", resolve("9002", 0).Label)
	require.Equal(t, "unknown", resolve("9002", 2147483647).Label)
	attr := resolve("9002", process.Process.Pid)
	require.Equal(t, "test app", attr.Label)
	client := &capturePortClient{}
	f := &forwarder{ctx: t.Context(), client: client}
	require.NoError(t, f.Forward("9002", attr))
	want := &tunnel.ForwardPortRequest{Port: "9002", ProcessPattern: pattern}
	require.True(t, proto.Equal(want, client.request))
}
