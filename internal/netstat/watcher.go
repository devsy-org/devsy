package netstat

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/log"
)

const (
	AutoForwardIgnore = config.AutoForwardIgnore
	AutoForwardSilent = config.AutoForwardSilent
)

// PortForwardAttribute carries port metadata resolved from portsAttributes
// in the devcontainer config. Downstream forwarders use this to apply
// protocol, label, and forwarding-policy decisions.
type PortForwardAttribute struct {
	Label            string
	Protocol         string
	OnAutoForward    string
	RequireLocalPort bool
	ElevateIfNeeded  bool
}

type Forwarder interface {
	Forward(port string, attr PortForwardAttribute) error
	StopForward(port string) error
}

// PortAttributeResolver resolves port forwarding attributes for a given port.
type PortAttributeResolver func(port string) PortForwardAttribute

// PortFilter decides whether a discovered port should be auto-forwarded.
// Return true to forward, false to skip.
type PortFilter func(port string) bool

//nolint:funcorder
func NewWatcher(forwarder Forwarder, opts ...WatcherOption) *Watcher {
	w := &Watcher{
		forwarder:      forwarder,
		forwardedPorts: map[string]bool{},
	}
	for _, o := range opts {
		o(w)
	}
	return w
}

// WatcherOption configures a Watcher.
type WatcherOption func(*Watcher)

// WithPortFilter sets a filter that is consulted before forwarding
// each auto-discovered port. Ports for which the filter returns false
// are silently skipped.
func WithPortFilter(f PortFilter) WatcherOption {
	return func(w *Watcher) { w.portFilter = f }
}

// WithPortAttributes configures the watcher with a port attribute resolver.
// When set, the watcher resolves attributes for each discovered port and
// passes them to the Forwarder. Ports with onAutoForward=ignore are skipped.
func WithPortAttributes(resolver PortAttributeResolver) WatcherOption {
	return func(w *Watcher) { w.attrResolver = resolver }
}

type Watcher struct {
	forwarder      Forwarder
	forwardedPorts map[string]bool
	portFilter     PortFilter
	attrResolver   PortAttributeResolver
}

func (w *Watcher) Run(ctx context.Context) error {
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(time.Second * 3):
			err := w.runOnce()
			if err != nil {
				log.Errorf("Error watching ports: %v", err)
			}
		}
	}
}

func (w *Watcher) runOnce() error {
	newPorts, err := w.findPorts()
	if err != nil {
		return err
	}

	return w.reconcile(newPorts)
}

func (w *Watcher) reconcile(newPorts map[string]bool) error {
	stopErr := w.stopRemovedPorts(newPorts)
	startErr := w.startNewPorts(newPorts)
	return errors.Join(stopErr, startErr)
}

func (w *Watcher) stopRemovedPorts(newPorts map[string]bool) error {
	var failures []error
	for port := range w.forwardedPorts {
		if newPorts[port] {
			continue
		}
		log.Debugf("Stop port %s", port)
		if err := w.forwarder.StopForward(port); err != nil {
			failures = append(failures, fmt.Errorf("error stop forwarding port %s: %w", port, err))
			continue
		}
		delete(w.forwardedPorts, port)
	}
	return errors.Join(failures...)
}

func (w *Watcher) startNewPorts(newPorts map[string]bool) error {
	var failures []error
	for port := range newPorts {
		if w.forwardedPorts[port] {
			continue
		}
		if err := w.startPort(port); err != nil {
			failures = append(failures, err)
			continue
		}
		w.forwardedPorts[port] = true
	}
	return errors.Join(failures...)
}

func (w *Watcher) startPort(port string) error {
	if w.portFilter != nil && !w.portFilter(port) {
		log.Debugf("Skipping port %s (filtered)", port)
		return nil
	}

	attr := w.resolveAttr(port)
	if attr.OnAutoForward == AutoForwardIgnore {
		log.Debugf("Skipping port %s (onAutoForward=ignore)", port)
		return nil
	}

	if err := w.forwarder.Forward(port, attr); err != nil {
		return fmt.Errorf("error forwarding port %s: %w", port, err)
	}
	logDiscoveredPort(port, attr)
	return nil
}

func logDiscoveredPort(port string, attr PortForwardAttribute) {
	switch attr.OnAutoForward {
	case AutoForwardSilent, "":
		if attr.Label != "" {
			log.Debugf("Found open port %s (%s)", port, attr.Label)
		} else {
			log.Debugf("Found open port %s", port)
		}
	default:
		if attr.Label != "" {
			log.Infof("Found open port %s (%s)", port, attr.Label)
		} else {
			log.Infof("Found open port %s", port)
		}
	}
}

func (w *Watcher) resolveAttr(port string) PortForwardAttribute {
	if w.attrResolver == nil {
		return PortForwardAttribute{}
	}
	return w.attrResolver(port)
}

func (w *Watcher) findPorts() (map[string]bool, error) {
	tcpSocks, err := TCPSocks(func(s *SockTabEntry) bool {
		return s.State == Listen
	})
	if err != nil {
		return nil, err
	}

	tcp6Socks, err := TCP6Socks(func(s *SockTabEntry) bool {
		return s.State == Listen
	})
	if err != nil {
		return nil, err
	}
	tcpSocks = append(tcpSocks, tcp6Socks...)

	return listenPortsInRange(tcpSocks), nil
}

// listenPortsInRange collects the ports of listening sockets whose LocalAddr
// falls within the auto-forward range (1024-12000). Skips malformed entries
// with nil LocalAddr to avoid panics.
func listenPortsInRange(socks []SockTabEntry) map[string]bool {
	retSocks := map[string]bool{}
	for _, sock := range socks {
		if sock.LocalAddr == nil || sock.LocalAddr.Port < 1024 || sock.LocalAddr.Port > 12000 {
			continue
		}

		retSocks[strconv.Itoa(int(sock.LocalAddr.Port))] = true
	}
	return retSocks
}
