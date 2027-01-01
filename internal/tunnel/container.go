// Package tunnel provides the functions used by the CLI to tunnel into a container using either
// a tunneled connection from the workspace client (using a machine provider) or a direct SSH connection
// from the proxy client (Ssh, k8s or docker provider)
package tunnel

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"sync"
	"time"

	"al.essio.dev/pkg/shellescape"
	"github.com/devsy-org/devsy/internal/agent"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/transport"
	"github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/devsy-org/devsy/pkg/provider"
	devssh "github.com/devsy-org/devsy/pkg/ssh"
	"golang.org/x/crypto/ssh"
)

// ContainerTunnel manages the state of the tunnel to the container.
type ContainerTunnel struct {
	client               client.WorkspaceClient
	updateConfigInterval time.Duration
	user                 string
	workspaceExec        bool
	requireExisting      bool
	requireRunning       bool
}

// NewContainerTunnel constructs a ContainerTunnel using the workspace client, if proxy is True then
// the workspace's agent config is not periodically updated.
func NewContainerTunnel(client client.WorkspaceClient) *ContainerTunnel {
	updateConfigInterval := time.Second * 30
	return &ContainerTunnel{
		client:               client,
		updateConfigInterval: updateConfigInterval,
	}
}

// Handler defines what to do once the tunnel has a client established.
type Handler func(ctx context.Context, containerClient *ssh.Client) error

func (c *ContainerTunnel) ForExec(user string) *ContainerTunnel {
	selected := *c
	selected.user = user
	selected.workspaceExec = true
	return &selected
}

// RequireExisting makes the tunnel resume the workspace's existing container
// only. When the container is missing, or would need recreating, the tunnel
// fails instead of creating a replacement.
func (c *ContainerTunnel) RequireExisting() *ContainerTunnel {
	selected := *c
	selected.requireExisting = true
	return &selected
}

func (c *ContainerTunnel) RequireRunning() *ContainerTunnel {
	selected := *c
	selected.requireRunning = true
	return &selected
}

func (c *ContainerTunnel) WithoutConfigRefresh() *ContainerTunnel {
	selected := *c
	selected.updateConfigInterval = 0
	return &selected
}

// Run creates an "outer" tunnel to the host to start the SSH server so that the "inner" tunnel can
// connect to the container over SSH.
func (c *ContainerTunnel) Run(
	ctx context.Context,
	handler Handler,
	cfg *config.Config,
	envVars map[string]string,
) error {
	if handler == nil {
		return nil
	}

	timeout := config.ParseTimeOption(cfg, config.ContextOptionAgentInjectTimeout)

	conn, err := transport.OpenCallbackConn(
		ctx,
		func(ctx context.Context, stdin io.Reader, stdout io.Writer) error {
			return c.runHostTunnel(ctx, stdin, stdout, timeout)
		},
		transport.CallbackConnOptions{
			LocalAddr:  transport.NewAddr("workspace"),
			RemoteAddr: transport.NewAddr("provider:" + c.client.Provider()),
		},
	)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	return transport.RunManaged(transport.RunManagedOptions{
		Parent:        ctx,
		Conn:          conn,
		TransportSide: transport.SideProvider,
		Metadata: transport.LogMetadata{
			Provider: c.client.Provider(), Mode: workspaceSubcommand,
			Workspace: c.client.Workspace(), TransportImpl: "callback",
		},
		Handler: func(ctx context.Context) error {
			sshClient, err := devssh.ClientFromManagedConn(ctx, conn, devssh.ManagedClientOptions{})
			if err != nil {
				return fmt.Errorf("create ssh client: %w", err)
			}
			defer log.Debugf("connection to container closed")
			log.Debugf("connected to host")
			updateCtx, cancelUpdate := context.WithCancel(ctx)
			var updateWG sync.WaitGroup
			if c.updateConfigInterval > 0 {
				updateWG.Go(func() {
					c.updateConfig(updateCtx, sshClient)
				})
			}
			defer stopUpdateThenClose(cancelUpdate, &updateWG, sshClient)
			if err := c.runInContainer(ctx, sshClient, handler, envVars); err != nil {
				return fmt.Errorf("run in container: %w", err)
			}
			return nil
		},
	})
}

// stopUpdateThenClose cancels the periodic config-update and waits
// for it to fully exit before closing sshClient.
func stopUpdateThenClose(
	cancelUpdate context.CancelFunc,
	updateWG *sync.WaitGroup,
	sshClient io.Closer,
) {
	cancelUpdate()
	updateWG.Wait()
	_ = sshClient.Close()
}

// runHostTunnel injects the devsy agent onto the host and starts the SSH server,
// forwarding stdio through the provided pipes.
func (c *ContainerTunnel) runHostTunnel(
	ctx context.Context,
	stdinReader io.Reader, stdoutWriter io.Writer,
	timeout time.Duration,
) error {
	writer, closeAndDrain := internalProcessStderr(log.PassthroughWriter())
	defer closeAndDrain()
	defer log.Debugf("Tunnel to host closed")

	command := shellescape.Quote(c.client.AgentPath()) + " internal ssh-server --stdio"
	command += log.ForwardFlagString()
	return agent.InjectAgent(ctx, &agent.InjectOptions{
		Exec: func(ctx context.Context, command string, stdin io.Reader, stdout io.Writer, stderr io.Writer) error {
			return c.client.Command(ctx, client.CommandOptions{
				Command:   command,
				Stdin:     stdin,
				Stdout:    stdout,
				Stderr:    stderr,
				RawStdout: true,
			})
		},
		IsLocal:         c.client.AgentLocal(),
		RemoteAgentPath: c.client.AgentPath(),
		DownloadURL:     c.client.AgentURL(),
		Command:         command,
		Stdin:           stdinReader,
		Stdout:          stdoutWriter,
		Stderr:          writer,
		Timeout:         timeout,
	})
}

func internalProcessStderr(fallback io.WriteCloser) (io.WriteCloser, func()) {
	writer, done := log.PipeJSONStreamWithFallback(fallback)
	return writer, func() {
		_ = writer.Close()
		<-done
		_ = fallback.Close()
	}
}

// updateConfig is called periodically to keep the workspace agent config up to date.
func (c *ContainerTunnel) updateConfig(ctx context.Context, sshClient *ssh.Client) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(c.updateConfigInterval):
			c.refreshAgentConfig(ctx, sshClient)
		}
	}
}

func (c *ContainerTunnel) refreshAgentConfig(ctx context.Context, sshClient *ssh.Client) {
	log.Debugf("Start refresh")

	err := c.client.RefreshOptions(ctx, nil, false)
	if err != nil {
		log.Errorf("Error refreshing workspace options: %v", err)
		return
	}

	workspaceInfo, agentInfo, err := c.client.AgentInfo(provider.CLIOptions{ContainerTunnel: true})
	if err != nil {
		log.Errorf("Error compressing workspace info: %v", err)
		return
	}

	command := updateConfigCommand(
		c.client.AgentPath(),
		workspaceInfo,
		agentInfo.Agent.DataPath,
	)
	log.Debugf("Run command in container: %s", command)

	buf := &containerTunnelOutput{}
	err = devssh.Run(ctx, devssh.RunOptions{
		Client:  sshClient,
		Command: command,
		Stdout:  buf,
		Stderr:  buf,
	})
	if err != nil {
		log.Errorf("Error updating remote workspace: %s%v", buf.String(), err)
		return
	}
	log.Debugf("Out: %s", buf.String())
}

func updateConfigCommand(agentPath, workspaceInfo, dataPath string) string {
	command := fmt.Sprintf(
		"%s internal agent workspace update-config --workspace-info %s",
		shellescape.Quote(agentPath),
		shellescape.Quote(workspaceInfo),
	)
	if dataPath != "" {
		command += " --agent-dir " + shellescape.Quote(dataPath)
	}
	return command
}

// runInContainer uses the connected SSH client to execute handler on the remote.
func (c *ContainerTunnel) runInContainer(
	ctx context.Context,
	sshClient *ssh.Client,
	handler Handler,
	envVars map[string]string,
) error {
	workspaceInfo, info, err := c.client.AgentInfo(provider.CLIOptions{ContainerTunnel: true})
	if err != nil {
		return err
	}

	writer, closeAndDrain := internalProcessStderr(log.PassthroughWriter())
	defer closeAndDrain()

	requireExisting := c.requireExisting || len(info.ExecIDLabels) > 0
	command := containerTunnelCommand(c.client.AgentPath(), workspaceInfo, requireExisting)
	if c.requireRunning {
		command += " --" + names.RequireRunning
	}
	if c.workspaceExec {
		command += " --" + names.WorkspaceExec
	}
	command += log.ForwardFlagString()
	containerConn, err := devssh.OpenSessionConn(ctx, sshClient, devssh.SessionConnOptions{
		Command: command,
		Env:     envVars,
		Stderr:  writer,
	})
	if err != nil {
		return fmt.Errorf("open container transport: %w", err)
	}
	defer func() { _ = containerConn.Close() }()
	return transport.RunManaged(transport.RunManagedOptions{
		Parent:        ctx,
		Conn:          containerConn,
		TransportSide: transport.SideProvider,
		Metadata: transport.LogMetadata{
			Mode:          workspaceSubcommand,
			TransportImpl: "ssh_session",
		},
		Handler: func(ctx context.Context) error {
			containerClient, err := devssh.ClientFromManagedConn(
				ctx, containerConn, devssh.ManagedClientOptions{User: c.user},
			)
			if err != nil {
				return fmt.Errorf("ssh client: %w", err)
			}
			defer func() { _ = containerClient.Close() }()
			log.Debugf("connected to container")
			return handler(ctx, containerClient)
		},
	})
}

func containerTunnelCommand(agentPath, workspaceInfo string, requireExisting bool) string {
	command := fmt.Sprintf(
		"%s internal agent container-tunnel --workspace-info %s",
		shellescape.Quote(agentPath),
		shellescape.Quote(workspaceInfo),
	)
	if requireExisting {
		command += " --" + names.RequireExisting
	}
	return command
}

type containerTunnelOutput struct {
	mu     sync.Mutex
	buffer bytes.Buffer
}

func (b *containerTunnelOutput) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.Write(p)
}

func (b *containerTunnelOutput) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.String()
}
