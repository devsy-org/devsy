package sidecar

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"strconv"
	"time"

	"github.com/devsy-org/devsy/internal/pool/egress"
	"github.com/devsy-org/devsy/internal/pool/egress/channel"
)

// Options holds what a caller may add to a Config. The zero value is what
// the command uses.
type Options struct {
	Logger *slog.Logger
	// InterfaceAddrs defaults to net.InterfaceAddrs.
	InterfaceAddrs func() ([]net.Addr, error)
	// Listening is called with the proxy address once it is bound, before
	// the pool is told the proxy is ready.
	Listening func(net.Addr)
	// WrapRecorder wraps the recorder the proxy reports to. Tests use it to
	// hold a decision in flight.
	WrapRecorder func(egress.Recorder) egress.Recorder
	// StopGrace is how long a stop waits for decisions in flight before it
	// interrupts the channel to the pool. Zero means DefaultStopGrace.
	StopGrace time.Duration
}

// DefaultStopGrace is long enough for a healthy pool to take a decision and
// short enough that a stalled one cannot use up the container's stop period.
const DefaultStopGrace = 500 * time.Millisecond

func (o Options) stopGrace() time.Duration {
	if o.StopGrace > 0 {
		return o.StopGrace
	}
	return DefaultStopGrace
}

// Run serves the proxy until ctx ends and returns nil after a requested stop.
//
// It binds the proxy first and only then connects to the pool, so the ready
// line means the proxy is listening and the audit sender is healthy. On stop
// the proxy drains its handlers before closing the connection to the pool. Closing
// it earlier would drop the decisions of requests still in flight, so a stop
// waits StopGrace for them and then interrupts the channel.
func Run(ctx context.Context, cfg Config, opts Options) error {
	bind, err := resolveBind(cfg, opts.InterfaceAddrs)
	if err != nil {
		return err
	}
	proxy, sender, err := assemble(cfg, opts, bind)
	if err != nil {
		return err
	}
	addr, err := proxy.Listen()
	if err != nil {
		return err
	}
	stopRoutes, err := startRoutes(ctx, cfg, bind, sender)
	if err != nil {
		return err
	}
	if opts.Listening != nil {
		opts.Listening(addr)
	}
	senderCtx, stopSender := context.WithCancel(context.WithoutCancel(ctx))
	senderDone := make(chan error, 1)
	go func() { senderDone <- sender.Run(senderCtx) }()
	stopWatch := interruptAfterStop(ctx, opts.stopGrace(), sender)
	serveErr := errors.Join(proxy.Serve(ctx), stopRoutes())
	stopWatch()
	stopSender()
	if senderErr := <-senderDone; senderErr != nil {
		return errors.Join(serveErr, fmt.Errorf("egress sender stopped: %w", senderErr))
	}
	return serveErr
}

func resolveBind(cfg Config, interfaceAddrs func() ([]net.Addr, error)) (string, error) {
	prefix, err := cfg.bindPrefix()
	if err != nil {
		return "", err
	}
	if interfaceAddrs == nil {
		interfaceAddrs = net.InterfaceAddrs
	}
	addrs, err := interfaceAddrs()
	if err != nil {
		return "", errors.New("egress proxy bind: cannot list interface addresses")
	}
	ip, err := selectBindIP(prefix, addrs)
	if err != nil {
		return "", err
	}
	return net.JoinHostPort(ip.String(), strconv.Itoa(cfg.BindPort)), nil
}

func selectBindIP(prefix netip.Prefix, addrs []net.Addr) (netip.Addr, error) {
	var selected netip.Addr
	for _, addr := range addrs {
		ip := interfaceIP(addr)
		if !prefix.Contains(ip) {
			continue
		}
		if selected.IsValid() {
			return netip.Addr{}, errors.New(
				"egress proxy bind: more than one interface address matches bindNetwork",
			)
		}
		selected = ip
	}
	if unusableBindIP(selected) {
		return netip.Addr{}, errors.New(
			"egress proxy bind: no usable interface address matches bindNetwork",
		)
	}
	return selected, nil
}

func unusableBindIP(ip netip.Addr) bool {
	return !ip.IsValid() || ip.IsUnspecified() || ip.IsLoopback() ||
		ip.IsMulticast() || ip.IsLinkLocalUnicast()
}

func interfaceIP(addr net.Addr) netip.Addr {
	var ip net.IP
	switch a := addr.(type) {
	case *net.IPNet:
		ip = a.IP
	case *net.IPAddr:
		ip = a.IP
	}
	parsed, _ := netip.AddrFromSlice(ip)
	return parsed.Unmap()
}

// interruptAfterStop gives decisions in flight the grace to reach the pool
// once ctx ends, then interrupts the sender so a pool that stopped answering
// cannot hold the shutdown. The returned func ends the watch.
func interruptAfterStop(ctx context.Context, grace time.Duration, s decisions) func() {
	done := make(chan struct{})
	go func() {
		select {
		case <-done:
		case <-ctx.Done():
			select {
			case <-done:
			case <-time.After(grace):
				s.Interrupt()
			}
		}
	}()
	return func() { close(done) }
}

type decisions interface {
	egress.Recorder
	Healthy() bool
	Run(ctx context.Context) error
	Interrupt()
}

func newDecisions(cfg Config, logger *slog.Logger) (decisions, error) {
	if cfg.LogDecisions {
		return logDecisions{logger: logger}, nil
	}
	sender, err := channel.NewSender(channel.SenderConfig{Path: cfg.EventsSocket, Logger: logger})
	if err != nil {
		return nil, err
	}
	return sender, nil
}

func assemble(cfg Config, opts Options, bind string) (*egress.Proxy, decisions, error) {
	policy, err := cfg.policy()
	if err != nil {
		return nil, nil, err
	}
	sender, err := newDecisions(cfg, opts.Logger)
	if err != nil {
		return nil, nil, err
	}
	var rec egress.Recorder = sender
	if opts.WrapRecorder != nil {
		rec = opts.WrapRecorder(sender)
	}
	pc := proxyConfig(cfg, bind)
	pc.Dialer = egress.NewDialer(policy)
	pc.Recorder = rec
	pc.Logger = opts.Logger
	pc.Healthy = sender.Healthy
	proxy, err := egress.NewProxy(pc)
	if err != nil {
		return nil, nil, fmt.Errorf("egress proxy: %w", err)
	}
	return proxy, sender, nil
}

// proxyConfig maps the config fields the proxy reads. Zero limits keep the
// proxy defaults.
func proxyConfig(cfg Config, bind string) egress.Config {
	return egress.Config{
		Bind:        bind,
		SessionID:   cfg.SessionID,
		MaxConns:    cfg.MaxConns,
		IdleTimeout: time.Duration(cfg.IdleSeconds) * time.Second,
		MaxLifetime: time.Duration(cfg.LifetimeSeconds) * time.Second,
	}
}
