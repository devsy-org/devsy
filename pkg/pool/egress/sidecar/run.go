package sidecar

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"time"

	"github.com/devsy-org/devsy/pkg/pool/egress"
	"github.com/devsy-org/devsy/pkg/pool/egress/channel"
)

// Options holds what a caller may add to a Config. The zero value is what
// the command uses.
type Options struct {
	Logger *slog.Logger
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
// line means the proxy is listening. On stop the proxy ends first and drains
// its handlers, and only then is the connection to the pool closed. Closing
// it earlier would drop the decisions of requests still in flight, so a stop
// waits StopGrace for them and then interrupts the channel.
func Run(ctx context.Context, cfg Config, opts Options) error {
	proxy, sender, err := assemble(cfg, opts)
	if err != nil {
		return err
	}
	addr, err := proxy.Listen()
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
	serveErr := proxy.Serve(ctx)
	stopWatch()
	stopSender()
	<-senderDone
	return serveErr
}

// interruptAfterStop gives decisions in flight the grace to reach the pool
// once ctx ends, then interrupts the sender so a pool that stopped answering
// cannot hold the shutdown. The returned func ends the watch.
func interruptAfterStop(ctx context.Context, grace time.Duration, s *channel.Sender) func() {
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

func assemble(cfg Config, opts Options) (*egress.Proxy, *channel.Sender, error) {
	policy, err := cfg.policy()
	if err != nil {
		return nil, nil, err
	}
	sender, err := channel.NewSender(channel.SenderConfig{
		Path:   cfg.EventsSocket,
		Logger: opts.Logger,
	})
	if err != nil {
		return nil, nil, err
	}
	var rec egress.Recorder = sender
	if opts.WrapRecorder != nil {
		rec = opts.WrapRecorder(sender)
	}
	pc := proxyConfig(cfg)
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
func proxyConfig(cfg Config) egress.Config {
	return egress.Config{
		Bind:        cfg.Bind,
		SessionID:   cfg.SessionID,
		MaxConns:    cfg.MaxConns,
		IdleTimeout: time.Duration(cfg.IdleSeconds) * time.Second,
		MaxLifetime: time.Duration(cfg.LifetimeSeconds) * time.Second,
	}
}
