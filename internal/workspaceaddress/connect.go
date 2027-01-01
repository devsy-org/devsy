package workspaceaddress

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"time"

	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/stdio"
	devssh "github.com/devsy-org/devsy/pkg/ssh"
	"golang.org/x/crypto/ssh"
)

const (
	connectBudget = time.Minute
	exitGrace     = 5 * time.Second
)

type Conn interface {
	DialContext(ctx context.Context, network, address string) (net.Conn, error)
	Output(command string) ([]byte, error)
	Done() <-chan struct{}
	Close() error
}

type Purpose int

const (
	Forwarding Purpose = iota
	Heartbeat
)

type Connector func(ctx context.Context, record Record, purpose Purpose) (Conn, error)

type sshConn struct {
	*ssh.Client
	command *exec.Cmd
	done    chan struct{}
}

func (c *sshConn) Output(command string) ([]byte, error) {
	session, err := c.NewSession()
	if err != nil {
		return nil, err
	}
	defer func() { _ = session.Close() }()
	return session.Output(command)
}

func (c *sshConn) Done() <-chan struct{} { return c.done }

func (c *sshConn) Close() error {
	err := c.Client.Close()
	select {
	case <-c.done:
	case <-time.After(exitGrace):
		_ = c.command.Process.Kill()
	}
	return err
}

func ConnectSSH(ctx context.Context, record Record, purpose Purpose) (Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, connectBudget)
	defer cancel()
	executable, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("locate executable: %w", err)
	}
	// #nosec G204 -- the current binary with arguments from the private registry
	command := exec.CommandContext(
		context.WithoutCancel(ctx), executable, connectArgs(record, purpose)...,
	)
	command.Stderr = os.Stderr
	input, err := command.StdinPipe()
	if err != nil {
		return nil, err
	}
	output, err := command.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := command.Start(); err != nil {
		return nil, fmt.Errorf("connect to workspace %s: %w", record.Workspace, err)
	}
	stop := context.AfterFunc(ctx, func() { _ = command.Process.Kill() })
	client, err := handshake(stdio.NewStdioStream(output, input))
	if !stop() || err != nil {
		_ = command.Process.Kill()
		_ = command.Wait()
		return nil, fmt.Errorf(
			"connect to workspace %s: %w", record.Workspace, errors.Join(err, ctx.Err()),
		)
	}
	conn := &sshConn{Client: client, command: command, done: make(chan struct{})}
	go func() {
		_ = command.Wait()
		_ = client.Close()
		close(conn.done)
	}()
	return conn, nil
}

func handshake(conn net.Conn) (*ssh.Client, error) {
	clientConfig, err := devssh.ConfigFromKeyBytes(nil)
	if err != nil {
		return nil, err
	}
	sshConn, channels, requests, err := ssh.NewClientConn(conn, "stdio", clientConfig)
	if err != nil {
		return nil, err
	}
	return ssh.NewClient(sshConn, channels, requests), nil
}

func connectArgs(record Record, purpose Purpose) []string {
	args := []string{
		"workspace", "ssh", record.Workspace,
		names.FlagValue(names.Context, record.Context),
		names.FlagTrue(names.Stdio),
		names.FlagTrue(names.ForwardingOnly),
	}
	if purpose == Forwarding {
		args = append(args, names.FlagTrue(names.NoActivity))
	}
	return args
}
