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
	ProcessPattern   string
	RequireLocalPort bool
	ElevateIfNeeded  bool
}

type Forwarder interface {
	Forward(port string, attr PortForwardAttribute) error
	StopForward(port string) error
}

// PortAttributeResolver resolves port forwarding attributes for a given port.
type PortAttributeResolver func(port string, pid int) PortForwardAttribute

// PortFilter decides whether a discovered port should be auto-forwarded.
// Return true to forward, false to skip.
type PortFilter func(port string) bool

//nolint:funcorder
func NewWatcher(forwarder Forwarder, opts ...WatcherOption) *Watcher {
	w := &Watcher{
		forwarder: forwarder,
		ports:     make(map[string]watchedPort),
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
	return func(w *Watcher) {
		w.attrResolver = resolver
		w.skipProcess = false
	}
}

func WithNumericPortAttributes(resolver PortAttributeResolver) WatcherOption {
	return func(w *Watcher) {
		w.attrResolver = resolver
		w.skipProcess = true
	}
}

type Watcher struct {
	forwarder    Forwarder
	ports        map[string]watchedPort
	portFilter   PortFilter
	attrResolver PortAttributeResolver
	skipProcess  bool
}

type watchedPort struct {
	listener listenerIdentity
	attr     PortForwardAttribute
	stopping bool
}

type listenerIdentity struct {
	inode     string
	pid       int
	otherPIDs []int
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

func (w *Watcher) reconcile(newPorts map[string]listenerIdentity) error {
	var failures []error
	for port := range w.ports {
		if _, listening := newPorts[port]; listening {
			continue
		}
		if err := w.stopPort(port); err != nil {
			failures = append(failures, err)
		}
	}
	for port, listener := range newPorts {
		if err := w.reconcilePort(port, listener); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

func (w *Watcher) reconcilePort(port string, listener listenerIdentity) error {
	previous, tracked := w.ports[port]
	stable := tracked && !previous.stopping
	if stable && listener.unchangedWithoutProcess(previous.listener) {
		return nil
	}

	attr := w.resolveAttr(port, listener)
	if stable && previous.attr == attr {
		previous.listener = listener
		w.ports[port] = previous
		return nil
	}
	if err := w.stopPort(port); err != nil {
		return err
	}
	if err := w.startPort(port, attr); err != nil {
		return err
	}
	w.ports[port] = watchedPort{listener: listener, attr: attr}
	return nil
}

func (w *Watcher) stopPort(port string) error {
	previous, tracked := w.ports[port]
	if !tracked {
		return nil
	}
	if previous.attr.OnAutoForward != AutoForwardIgnore {
		log.Debugf("Stop port %s", port)
		if err := w.forwarder.StopForward(port); err != nil {
			previous.stopping = true
			w.ports[port] = previous
			return fmt.Errorf("error stop forwarding port %s: %w", port, err)
		}
	}
	delete(w.ports, port)
	return nil
}

func (w *Watcher) startPort(port string, attr PortForwardAttribute) error {
	if attr.OnAutoForward == AutoForwardIgnore {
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

func (w *Watcher) resolveAttr(port string, listener listenerIdentity) PortForwardAttribute {
	if w.portFilter != nil && !w.portFilter(port) {
		log.Debugf("Skipping port %s (filtered)", port)
		return PortForwardAttribute{OnAutoForward: AutoForwardIgnore}
	}
	if w.attrResolver == nil {
		return PortForwardAttribute{}
	}
	attr := w.ownerAttributes(port, listener)
	if attr.OnAutoForward == AutoForwardIgnore {
		log.Debugf("Skipping port %s (onAutoForward=ignore)", port)
	}
	return attr
}

func (w *Watcher) ownerAttributes(port string, listener listenerIdentity) PortForwardAttribute {
	attr := w.attrResolver(port, listener.pid)
	for _, pid := range listener.otherPIDs {
		next := w.attrResolver(port, pid)
		if next.ProcessPattern != "" &&
			(attr.ProcessPattern == "" || next.ProcessPattern < attr.ProcessPattern) {
			attr = next
		}
	}
	return attr
}

func (w *Watcher) findPorts() (map[string]listenerIdentity, error) {
	return w.findPortsFrom(readSocktab, extractProcInfo)
}

func (w *Watcher) findPortsFrom(
	read func(string, AcceptFn) ([]SockTabEntry, error),
	associate func([]SockTabEntry),
) (map[string]listenerIdentity, error) {
	socks, err := read(pathTCPTab, eligibleListener)
	if err != nil {
		return nil, err
	}
	tcp6Socks, err := read(pathTCP6Tab, eligibleListener)
	if err != nil {
		return nil, err
	}
	if w.attrResolver == nil || w.skipProcess {
		return w.listenPortsInRange(socks, tcp6Socks), nil
	}
	socks = append(socks, tcp6Socks...)
	if len(socks) > 0 {
		associate(socks)
	}
	return w.listenPortsInRange(socks), nil
}

func eligibleListener(sock *SockTabEntry) bool {
	return sock.State == Listen && inForwardRange(sock.LocalAddr)
}

func inForwardRange(addr *SockAddr) bool {
	return addr != nil && addr.Port >= 1024 && addr.Port <= 12000
}

// listenPortsInRange collects the ports of listening sockets whose LocalAddr
// falls within the auto-forward range (1024-12000). Skips malformed entries
// with nil LocalAddr to avoid panics.
func (w *Watcher) listenPortsInRange(tables ...[]SockTabEntry) map[string]listenerIdentity {
	listeners := make(map[string]listenerIdentity)
	for _, socks := range tables {
		for i := range socks {
			w.selectListener(listeners, &socks[i])
		}
	}
	return listeners
}

func (w *Watcher) selectListener(listeners map[string]listenerIdentity, sock *SockTabEntry) {
	if !inForwardRange(sock.LocalAddr) {
		return
	}
	port := strconv.Itoa(int(sock.LocalAddr.Port))
	candidate := listenerIdentity{inode: sock.ino, otherPIDs: sock.otherPIDs}
	if sock.Process != nil {
		candidate.pid = sock.Process.Pid
	}
	selected, found := listeners[port]
	if !found || candidate.preferredTo(selected, w.ports[port].listener) {
		listeners[port] = candidate
	}
}

func (l listenerIdentity) unchangedWithoutProcess(previous listenerIdentity) bool {
	return l.pid == 0 && l.sameOwner(previous)
}

func (l listenerIdentity) sameOwner(other listenerIdentity) bool {
	return l.inode == other.inode && l.pid == other.pid
}

func (l listenerIdentity) preferredTo(other, previous listenerIdentity) bool {
	if (l.pid == 0) != (other.pid == 0) {
		return l.pid != 0
	}
	if l.sameOwner(previous) || other.sameOwner(previous) {
		return l.sameOwner(previous)
	}
	if l.pid != other.pid {
		return l.pid < other.pid
	}
	return l.inode < other.inode
}
