package workspace

import (
	"context"
	"io"
	"math"
	"os"
	"testing"
	"time"

	"github.com/devsy-org/devsy/internal/ide/opener"
	"github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/client/clientimplementation"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/shirou/gopsutil/v4/process"
	"github.com/stretchr/testify/require"
)

type tunnelDeleteClient struct{ preResolvedDeleteClient }

func (c *tunnelDeleteClient) Delete(_ context.Context, _ client.DeleteOptions) error {
	return clientimplementation.DeleteWorkspaceFolder(
		clientimplementation.DeleteWorkspaceFolderParams{
			Context: c.config.Context, WorkspaceID: c.config.ID,
		},
	)
}

func TestDeleteReapsBrowserTunnel(t *testing.T) {
	const child = "DEVSY_TEST_DELETE_TUNNEL_CHILD"
	if os.Getenv(child) == "1" {
		_, _ = io.Copy(io.Discard, os.Stdin)
		return
	}
	isolateByUIDHome(t)
	ws := &provider.Workspace{ID: chosen, UID: "tunnel-workspace", Context: testDefaultContext}
	saveWorkspace(t, ws)
	terminated := startDeleteTunnelProcess(t, child, ws)
	c := &tunnelDeleteClient{preResolvedDeleteClient{workspaceID: ws.ID, config: ws}}
	cfg := &config.Config{
		DefaultContext: ws.Context,
		Contexts:       map[string]*config.ContextConfig{ws.Context: {}},
	}

	_, err := Delete(t.Context(), DeleteOptions{DevsyConfig: cfg, Client: c, Force: true})

	require.NoError(t, err)
	select {
	case <-terminated:
	case <-time.After(time.Second):
		t.Fatal("delete removed the workspace but left its browser tunnel process running")
	}
}

func startDeleteTunnelProcess(t *testing.T, child string, ws *provider.Workspace) <-chan struct{} {
	t.Helper()
	executable, err := os.Executable()
	require.NoError(t, err)
	reader, writer, err := os.Pipe()
	require.NoError(t, err)
	defer func() { _ = reader.Close() }()
	childProc, err := os.StartProcess(
		executable,
		[]string{executable, "-test.run=^TestDeleteReapsBrowserTunnel$"},
		&os.ProcAttr{
			Env:   append(os.Environ(), child+"=1"),
			Files: []*os.File{reader, os.Stdout, os.Stderr},
		},
	)
	if err != nil {
		_ = writer.Close()
		t.Fatalf("start tunnel test process: %v", err)
	}
	terminated := make(chan struct{})
	go func() {
		_, _ = childProc.Wait()
		close(terminated)
	}()
	t.Cleanup(func() {
		_ = writer.Close()
		<-terminated
	})
	recordDeleteTunnelProcess(t, ws, childProc.Pid)
	return terminated
}

func recordDeleteTunnelProcess(t *testing.T, ws *provider.Workspace, pid int) {
	t.Helper()
	if pid <= 0 || pid > math.MaxInt32 {
		t.Errorf("tunnel PID %d is out of range", pid)
		return
	}
	p, err := process.NewProcess(int32(pid))
	require.NoError(t, err)
	created, err := p.CreateTime()
	require.NoError(t, err)
	require.NoError(t, opener.WriteTunnelState(ws.Context, ws.ID, opener.TunnelState{
		PID: pid, CreateTime: created, TargetURL: "http://localhost:8080/",
	}))
}
