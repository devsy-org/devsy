package tunnel

import (
	"context"
	"fmt"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/devsy-org/devsy/internal/netstat"
	portpkg "github.com/devsy-org/devsy/internal/port"
	config2 "github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/log"
	devssh "github.com/devsy-org/devsy/pkg/ssh"
	"golang.org/x/crypto/ssh"
)

const (
	tcp = "tcp"
)

// PortAttributeResolver resolves port attributes for a given port string.
type PortAttributeResolver func(port string) config2.PortAttribute

// newForwarder returns a new forwarder using an SSH client and list of ports to forward,
// for each port a new go routine is used to manage the SSH channel.
func newForwarder(
	sshClient *ssh.Client,
	forwardedPorts []string,
	resolver PortAttributeResolver,
) netstat.Forwarder {
	return &forwarder{
		sshClient:      sshClient,
		forwardedPorts: forwardedPorts,
		portMap:        map[string]context.CancelFunc{},
		resolver:       resolver,
	}
}

// forwarder multiplexes a SSH client to forward ports to the remote container.
type forwarder struct {
	sync.Mutex

	sshClient      *ssh.Client
	forwardedPorts []string
	resolver       PortAttributeResolver

	portMap    map[string]context.CancelFunc
	openedOnce map[string]bool
}

// Forward opens an SSH channel in the existing connection with channel type "direct-tcpip" to forward the local port.
func (f *forwarder) Forward(port string, _ netstat.PortForwardAttribute) error {
	f.Lock()
	defer f.Unlock()

	if f.isExcluded(port) || f.portMap[port] != nil {
		return nil
	}

	attr := f.resolveAttr(port)
	if !attr.ShouldAutoForward() {
		log.Debugf("Skipping port %s: onAutoForward=ignore", port)
		return nil
	}

	localAddr := "localhost:" + port
	if err := ensureLocalPortAvailable(port, localAddr, attr); err != nil {
		return err
	}

	warnIfElevationNeeded(port, attr)

	cancelCtx, cancel := context.WithCancel(context.Background())
	f.portMap[port] = cancel

	logStartForwarding(port, attr)

	go func(port string) {
		network := tcp
		err := devssh.PortForward(
			cancelCtx,
			f.sshClient,
			devssh.PortForwardOpts{
				LocalNetwork:  network,
				LocalAddr:     localAddr,
				RemoteNetwork: network,
				RemoteAddr:    "localhost:" + port,
			},
		)
		if err != nil {
			log.Errorf("Error port forwarding %s: %v", port, err)
			f.Lock()
			if cancelCtx.Err() == nil && f.portMap[port] != nil {
				cancel()
				delete(f.portMap, port)
			}
			f.Unlock()
		}
	}(port)

	f.maybeOpenBrowser(cancelCtx, port, attr)

	return nil
}

func ensureLocalPortAvailable(port, localAddr string, attr config2.PortAttribute) error {
	if !attr.RequireLocalPort {
		return nil
	}
	if ok, _ := portpkg.IsAvailable(localAddr); !ok {
		log.Warnf("Port %s required but unavailable, skipping forward", port)
		return fmt.Errorf("required local port %s unavailable", port)
	}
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

	if f.isExcluded(port) || f.portMap[port] == nil {
		return nil
	}

	attr := f.resolveAttr(port)
	label := attr.Label
	if label != "" {
		log.Infof("Stop port-forwarding on port %s (%s)", port, label)
	} else {
		log.Infof("Stop port-forwarding on port %s", port)
	}
	f.portMap[port]()
	delete(f.portMap, port)

	return nil
}

func (f *forwarder) isExcluded(port string) bool {
	return slices.Contains(f.forwardedPorts, port)
}

func (f *forwarder) resolveAttr(port string) config2.PortAttribute {
	if f.resolver == nil {
		return config2.PortAttribute{}
	}
	return f.resolver(port)
}

// NewPortAttributeResolver builds a resolver from the devcontainer config.
func NewPortAttributeResolver(
	portsAttrs map[string]config2.PortAttribute,
	fallback *config2.PortAttribute,
) PortAttributeResolver {
	return func(port string) config2.PortAttribute {
		portNum, err := strconv.Atoi(port)
		if err != nil {
			return config2.PortAttribute{}
		}
		return config2.ResolvePortAttribute(portNum, portsAttrs, fallback)
	}
}
