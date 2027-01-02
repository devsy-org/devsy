package workspace

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"

	"github.com/devsy-org/devsy/internal/port"
	"github.com/devsy-org/devsy/pkg/log"
	devssh "github.com/devsy-org/devsy/pkg/ssh"
	"golang.org/x/crypto/ssh"
)

func (cmd *SSHCmd) forwardTimeout() (time.Duration, error) {
	if cmd.ForwardPortsTimeout == "" {
		return 0, nil
	}

	timeout, err := time.ParseDuration(cmd.ForwardPortsTimeout)
	if err != nil {
		return 0, fmt.Errorf("parse forward ports timeout: %w", err)
	}

	log.Infof("using port forwarding timeout of %s", cmd.ForwardPortsTimeout)
	return timeout, nil
}

func (cmd *SSHCmd) standaloneReverse() bool {
	return len(cmd.ReverseForwardPorts) > 0 && !cmd.GPGAgentForwarding
}

// forwardPortsIfRequested handles -L/-R forwarding when requested. The returned
// bool reports whether forwarding took over (the caller should return err).
// -L and -R together are not supported.
func (cmd *SSHCmd) forwardPortsIfRequested(
	ctx context.Context,
	sshClient *ssh.Client,
) (bool, error) {
	hasForward := len(cmd.ForwardPorts) > 0
	hasReverse := cmd.standaloneReverse()
	if hasForward && hasReverse {
		return true, fmt.Errorf("-L and -R cannot be combined in a single ssh invocation")
	}
	if !hasForward && !hasReverse {
		return false, nil
	}
	timeout, err := cmd.forwardTimeout()
	if err != nil {
		return true, err
	}

	mappings, direction := cmd.ForwardPorts, directionForward
	if hasReverse {
		mappings, direction = cmd.ReverseForwardPorts, directionReverse
	}
	run := portForwardRun{portMappings: mappings, timeout: timeout, dir: direction}
	if cmd.forwards == nil {
		return true, runPortForwards(ctx, sshClient, run)
	}
	return true, cmd.watchForwards(ctx, sshClient, run)
}

type forwardDirection struct {
	logLabel string
	forward  func(context.Context, *ssh.Client, port.Mapping, time.Duration, func(net.Addr)) error
}

var (
	directionForward = forwardDirection{
		logLabel: "port-forward",
		forward: func(
			ctx context.Context,
			client *ssh.Client,
			mapping port.Mapping,
			timeout time.Duration,
			listening func(net.Addr),
		) error {
			var config net.ListenConfig
			listener, err := config.Listen(ctx, mapping.Host.Protocol, mapping.Host.Address)
			if err != nil {
				return err
			}
			listening(listener.Addr())
			log.Infof(
				"Forwarding local %s/%s to remote %s/%s",
				mapping.Host.Protocol,
				listener.Addr(),
				mapping.Container.Protocol,
				mapping.Container.Address,
			)
			return devssh.RunPortForward(ctx, client, devssh.ForwardOpts{
				Listener:         listener,
				RemoteAddr:       mapping.Container.Address,
				ExitAfterTimeout: timeout,
			}, mapping.Container.Protocol)
		},
	}
	directionReverse = forwardDirection{
		logLabel: "reverse port-forward",
		forward: func(
			ctx context.Context,
			client *ssh.Client,
			mapping port.Mapping,
			timeout time.Duration,
			listening func(net.Addr),
		) error {
			listener, err := devssh.ReverseListen(
				client,
				mapping.Host.Protocol,
				mapping.Host.Address,
			)
			if err != nil {
				return err
			}
			listening(listener.Addr())
			bound := boundReverseForward{mapping: mapping, listener: listener}
			return bound.run(ctx, client, timeout)
		},
	}
)

type portForwardRun struct {
	portMappings []string
	timeout      time.Duration
	dir          forwardDirection
	bound        *sync.Map
}

// runPortForwards starts one forwarding goroutine per mapping and blocks
// until every mapping has exited cleanly (idle timeout or EOF), one reports
// a real error, or ctx is done. A single mapping's clean exit doesn't tear
// down the others: with multiple -L/-R mappings, an idle timeout on one
// shouldn't end the whole session while its siblings are still useful.
func runPortForwards(ctx context.Context, containerClient *ssh.Client, run portForwardRun) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	errChan := make(chan error, len(run.portMappings))
	for _, portMapping := range run.portMappings {
		mapping, err := port.ParsePortSpec(portMapping)
		if err != nil {
			return fmt.Errorf("parse port mapping: %w", err)
		}

		go runPortForward(ctx, containerClient, singlePortForward{
			dir:         run.dir,
			timeout:     run.timeout,
			portMapping: portMapping,
			mapping:     mapping,
			errChan:     errChan,
			bound:       run.bound,
		})
	}

	for range run.portMappings {
		select {
		case err := <-errChan:
			if err != nil {
				return err
			}
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

// singlePortForward bundles a single runPortForward invocation's inputs so
// it stays within the linter's argument-count limit.
type singlePortForward struct {
	dir         forwardDirection
	timeout     time.Duration
	portMapping string
	mapping     port.Mapping
	errChan     chan<- error
	bound       *sync.Map
}

func (f singlePortForward) listening(address net.Addr) {
	if f.bound != nil {
		f.bound.Store(f.portMapping, address.String())
	}
}

// runPortForward runs a single mapping's forward and reports its outcome on
// f.errChan: nil for a clean exit (idle timeout or EOF), the wrapped error
// otherwise.
func runPortForward(ctx context.Context, containerClient *ssh.Client, f singlePortForward) {
	if f.bound != nil {
		if address, ok := f.bound.Load(f.portMapping); ok {
			f.mapping.Host.Address, _ = address.(string)
		}
	}
	err := f.dir.forward(ctx, containerClient, f.mapping, f.timeout, f.listening)
	if errors.Is(err, devssh.ErrIdleTimeout) {
		log.Infof("%s %s exited due to idle timeout", f.dir.logLabel, f.portMapping)
		f.errChan <- nil
		return
	}
	if err == nil || errors.Is(err, io.EOF) {
		f.errChan <- nil
		return
	}
	f.errChan <- fmt.Errorf("error forwarding %s: %w", f.portMapping, err)
}

type boundReverseForward struct {
	portMapping string
	mapping     port.Mapping
	listener    net.Listener
}

func (b boundReverseForward) run(
	ctx context.Context,
	client *ssh.Client,
	timeout time.Duration,
) error {
	address := b.listener.Addr().String()
	log.Infof(
		"Reverse forwarding remote %s/%s to local %s/%s",
		b.mapping.Host.Protocol,
		address,
		b.mapping.Container.Protocol,
		b.mapping.Container.Address,
	)
	return devssh.RunReverseForward(ctx, client, devssh.ReverseForwardOpts{
		Listener:         b.listener,
		RemoteAddr:       address,
		LocalNetwork:     b.mapping.Container.Protocol,
		LocalAddr:        b.mapping.Container.Address,
		ExitAfterTimeout: timeout,
	})
}

// managedReverseForward owns the GPG socket's reverse-forward loop. done
// receives its terminal result after the listener has been closed.
type managedReverseForward struct {
	cancel context.CancelFunc
	done   <-chan error
}

type managedReverseForwardRun struct {
	ctx      context.Context
	cancel   context.CancelFunc
	client   *ssh.Client
	forward  boundReverseForward
	timeout  time.Duration
	doneChan chan<- error
}

func (cmd *SSHCmd) startReverseForwardsAndWait(
	ctx context.Context,
	containerClient *ssh.Client,
	portMappings []string,
) (*managedReverseForward, error) {
	timeout, err := cmd.forwardTimeout()
	if err != nil {
		return nil, err
	}

	bound, err := bindReverseForwards(containerClient, portMappings)
	if err != nil {
		return nil, err
	}

	forwardCtx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go runManagedReverseForward(managedReverseForwardRun{
		ctx:      forwardCtx,
		cancel:   cancel,
		client:   containerClient,
		forward:  bound[0],
		timeout:  timeout,
		doneChan: done,
	})
	for _, b := range bound[1:] {
		go runReverseForwardInBackground(ctx, containerClient, b, timeout)
	}

	return &managedReverseForward{cancel: cancel, done: done}, nil
}

func runManagedReverseForward(run managedReverseForwardRun) {
	defer close(run.doneChan)
	err := run.forward.run(run.ctx, run.client, run.timeout)
	if err != nil && !errors.Is(err, devssh.ErrIdleTimeout) && !errors.Is(err, io.EOF) &&
		!errors.Is(err, context.Canceled) {
		log.Errorf("error forwarding %s: %v", run.forward.portMapping, err)
		err = fmt.Errorf("error forwarding %s: %w", run.forward.portMapping, err)
	}
	run.cancel()
	run.doneChan <- err
}

func bindReverseForwards(
	containerClient *ssh.Client,
	portMappings []string,
) ([]boundReverseForward, error) {
	var bound []boundReverseForward
	closeBound := func() {
		for _, b := range bound {
			_ = b.listener.Close()
		}
	}
	for _, portMapping := range portMappings {
		mapping, err := port.ParsePortSpec(portMapping)
		if err != nil {
			closeBound()
			return nil, fmt.Errorf("parse port mapping: %w", err)
		}

		listener, err := devssh.ReverseListen(
			containerClient,
			mapping.Host.Protocol,
			mapping.Host.Address,
		)
		if err != nil {
			closeBound()
			return nil, fmt.Errorf("listen for reverse forward %s: %w", portMapping, err)
		}
		bound = append(bound, boundReverseForward{portMapping, mapping, listener})
	}
	return bound, nil
}

func runReverseForwardInBackground(
	ctx context.Context,
	containerClient *ssh.Client,
	b boundReverseForward,
	timeout time.Duration,
) {
	err := b.run(ctx, containerClient, timeout)
	if err != nil && !errors.Is(err, devssh.ErrIdleTimeout) && !errors.Is(err, io.EOF) {
		log.Errorf("error forwarding %s: %v", b.portMapping, err)
	}
}
