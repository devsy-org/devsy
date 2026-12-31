package tunnel

import (
	"context"
	"fmt"
	"net"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/devsy-org/devsy/internal/netstat"
	config2 "github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/log"
	devssh "github.com/devsy-org/devsy/pkg/ssh"
	"golang.org/x/crypto/ssh"
)

const (
	tcp = "tcp"
)

type PortAttributeResolver func(port, processPattern string) config2.PortAttribute

// newForwarder returns a new forwarder using an SSH client and list of ports to forward,
// for each port a new go routine is used to manage the SSH channel.
func newForwarder(
	sshClient *ssh.Client,
	excludedPorts []string,
	resolver PortAttributeResolver,
) *forwarder {
	return &forwarder{
		sshClient:     sshClient,
		excludedPorts: excludedPorts,
		portMap:       map[string]activeForward{},
		resolver:      resolver,
	}
}

// forwarder multiplexes a SSH client to forward ports to the remote container.
type forwarder struct {
	sync.Mutex

	sshClient     *ssh.Client
	excludedPorts []string
	resolver      PortAttributeResolver

	portMap    map[string]activeForward
	openedOnce map[string]bool
}

type activeForward struct {
	listener net.Listener
	cancel   context.CancelFunc
	label    string
}

func (a activeForward) stop() {
	a.cancel()
	_ = a.listener.Close()
}

// Forward opens an SSH channel in the existing connection with channel type "direct-tcpip" to forward the local port.
func (f *forwarder) Forward(port string, hint netstat.PortForwardAttribute) error {
	f.Lock()
	defer f.Unlock()

	if f.portMap == nil {
		return context.Canceled
	}
	if f.isExcluded(port) || f.portMap[port].listener != nil {
		return nil
	}

	attr := f.resolveAttr(port, hint.ProcessPattern)
	if !attr.ShouldAutoForward() {
		log.Debugf("Skipping port %s: onAutoForward=ignore", port)
		return nil
	}

	ctx := context.Background()
	warnIfElevationNeeded(port, attr)
	listener, err := listenForwardPort(ctx, port, attr)
	if err != nil {
		if attr.RequireLocalPort {
			log.Warnf("Port %s required but unavailable, skipping forward", port)
		}
		return err
	}

	ctx, cancel := context.WithCancel(ctx)
	f.portMap[port] = activeForward{listener: listener, cancel: cancel, label: attr.Label}
	logStartForwarding(port, attr)
	go f.serveForward(ctx, port, listener)
	f.maybeOpenBrowser(ctx, port, attr)

	return nil
}

func warnIfElevationNeeded(port string, attr config2.PortAttribute) {
	if !attr.ElevateIfNeeded {
		return
	}
	portNum, _ := strconv.Atoi(port)
	if portNum >= 1024 {
		return
	}
	if runtime.GOOS == "linux" {
		log.Warnf(
			"Port %s requires elevation (elevateIfNeeded=true); privileged port binding not supported in tunnel mode",
			port,
		)
	} else {
		log.Warnf("Port %s: elevateIfNeeded is only applicable on Linux", port)
	}
}

func logStartForwarding(port string, attr config2.PortAttribute) {
	parts := []string{}
	if attr.Label != "" {
		parts = append(parts, attr.Label)
	}
	if attr.Protocol != "" {
		parts = append(parts, attr.Protocol)
	}
	if len(parts) > 0 {
		log.Infof("Start port-forwarding on port %s (%s)", port, strings.Join(parts, ", "))
	} else {
		log.Infof("Start port-forwarding on port %s", port)
	}
}

// StopForward stops the port forwarding for the given port.
func (f *forwarder) StopForward(port string) error {
	f.Lock()
	defer f.Unlock()

	active, ok := f.portMap[port]
	if !ok {
		return nil
	}

	label := active.label
	if label != "" {
		log.Infof("Stop port-forwarding on port %s (%s)", port, label)
	} else {
		log.Infof("Stop port-forwarding on port %s", port)
	}
	active.stop()
	delete(f.portMap, port)

	return nil
}

func (f *forwarder) close() {
	f.Lock()
	defer f.Unlock()
	for _, active := range f.portMap {
		active.stop()
	}
	f.portMap = nil
}

func (f *forwarder) serveForward(ctx context.Context, port string, listener net.Listener) {
	err := devssh.PortForwardWithListener(ctx, f.sshClient, devssh.ForwardOpts{
		Listener:   listener,
		RemoteAddr: net.JoinHostPort("localhost", port),
	})
	if err != nil && ctx.Err() == nil {
		log.Errorf("Error port forwarding %s: %v", port, err)
	}

	f.Lock()
	defer f.Unlock()
	if active := f.portMap[port]; active.listener == listener {
		active.cancel()
		delete(f.portMap, port)
	}
}

func listenForwardPort(
	ctx context.Context,
	port string,
	attr config2.PortAttribute,
) (net.Listener, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	listener, err := (&net.ListenConfig{}).Listen(ctx, tcp, net.JoinHostPort("localhost", port))
	if err != nil {
		if attr.RequireLocalPort {
			return nil, fmt.Errorf("required local port %s unavailable: %w", port, err)
		}
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		_ = listener.Close()
		return nil, err
	}
	return listener, nil
}

func (f *forwarder) isExcluded(port string) bool {
	return slices.Contains(f.excludedPorts, port)
}

func (f *forwarder) resolveAttr(port, pattern string) config2.PortAttribute {
	if f.resolver == nil {
		return config2.PortAttribute{}
	}
	return f.resolver(port, pattern)
}

// NewPortAttributeResolver builds a resolver from the devcontainer config.
func NewPortAttributeResolver(
	portsAttrs map[string]config2.PortAttribute,
	fallback *config2.PortAttribute,
) PortAttributeResolver {
	rules := config2.NewPortRules(portsAttrs, fallback)
	return func(port, pattern string) config2.PortAttribute {
		portNum, err := strconv.Atoi(port)
		if err != nil {
			return config2.PortAttribute{}
		}
		if attr, ok := rules.Number(portNum); ok {
			return attr
		}
		return rules.FromPattern(pattern)
	}
}
