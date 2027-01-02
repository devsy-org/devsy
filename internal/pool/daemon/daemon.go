// Package daemon owns the local pool engine and its sockets.
// Clients are trusted at the pool UID level, so prompt_file reads regular files that the pool UID can read.
// Output frames contain bounded tails from provider execution, not live output.
package daemon

import (
	"cmp"
	"context"
	"errors"
	"path/filepath"
	"time"

	"github.com/devsy-org/devsy/internal/pool/audit"
	"github.com/devsy-org/devsy/internal/pool/egress"
	"github.com/devsy-org/devsy/internal/pool/egress/channel"
	"github.com/devsy-org/devsy/internal/pool/engine"
	"github.com/devsy-org/devsy/internal/pool/poolconfig"
	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/devsy-org/devsy/internal/pool/provider/docker"
	"github.com/devsy-org/devsy/internal/pool/session"
	"github.com/devsy-org/devsy/internal/pool/specbuild"
)

// ShutdownGrace is the time allowed for cooperative shutdown work.
const ShutdownGrace = 30 * time.Second

const resultGrace = 2 * time.Second

// Backend adds leased event sockets to the pool provider.
type Backend interface {
	provider.Provider
	OpenEventsChannel(*channel.Hub, string, string, channel.Sink) (*channel.Channel, error)
}

// Config supplies the validated pool and the root containing pool directories.
type Config struct {
	Pool       *poolconfig.Pool
	Root       string
	NewBackend func(*session.Lock, *channel.Hub) Backend
	// PrepareRun checks the workspace for the requested ref before admission.
	PrepareRun func(context.Context, string) (specbuild.Built, error)
	Routes     map[string]egress.Route
	// SpawnSpec supplies unchecked specs for test fixtures only.
	SpawnSpec       func(session.Session) provider.Spec
	Handle          Handler
	grace           time.Duration
	shutdownContext func() (context.Context, context.CancelFunc)
	sweepClock      sweepClock
}

// Run reconciles and serves a pool until ctx ends. Run requires the caller to
// have checked that the host can enforce egress.
func Run(ctx context.Context, cfg Config) (err error) {
	if !supported(cfg) {
		return errors.New("pool up requires the docker or kubernetes provider")
	}
	name := cfg.Pool.Metadata.Name
	layout, err := session.NewLayout(cfg.Root, name)
	if err != nil {
		return err
	}
	lock, err := layout.Lock()
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, lock.Release()) }()
	store, err := session.OpenStore(layout.SessionsDir(), name, lock,
		session.LimitsFrom(cfg.Pool.Spec.Capacity))
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, store.Close()) }()
	writer, err := auditWriter(cfg.Pool, layout, lock)
	if err != nil {
		return err
	}
	return serve(ctx, runtimeConfig{cfg, lock, store, writer, layout.SocketPath()})
}

func supported(cfg Config) bool {
	if cfg.Pool == nil {
		return false
	}
	switch cfg.Pool.Spec.Provider.Name {
	case "docker":
		return true
	case "kubernetes":
		return cfg.NewBackend != nil
	default:
		return false
	}
}

type runtimeConfig struct {
	Config
	lock   *session.Lock
	store  *session.Store
	writer *audit.Writer
	socket string
}

func serve(ctx context.Context, cfg runtimeConfig) error {
	hub := channel.NewHub(nil)
	if cfg.NewBackend == nil {
		cfg.NewBackend = newDocker
	}
	backend := cfg.NewBackend(cfg.lock, hub)
	channels := eventChannels{Hub: hub, backend: backend, writer: cfg.writer}
	clock := cmp.Or[sweepClock](cfg.sweepClock, wallSweepClock{})
	lifecycle := cfg.Pool.Spec.Lifecycle
	eng, err := engine.New(engine.Config{
		Pool: cfg.lock.Pool(), Store: cfg.store, Audit: cfg.writer,
		Provider: backend, Channels: channels, SpawnSpec: cfg.SpawnSpec,
		ProviderName: cfg.Pool.Spec.Provider.Name,
		SpawnTimeout: lifecycle.SpawnTimeout.Duration,
		IdleTimeout:  lifecycle.IdleTimeout.Duration,
		TTL:          lifecycle.TTL.Duration,
		Stopping:     func() bool { return ctx.Err() != nil },
		Now:          clock.Now,
		WaitForSlot:  cfg.Pool.Spec.Capacity.MaxQueued > 0,
	})
	if err != nil {
		return err
	}
	if _, err := eng.Reconcile(ctx); err != nil {
		return err
	}
	outputs := outputStore{dir: filepath.Join(cfg.lock.Dir(), outputsName)}
	outputs.removeTemporary(ctx)
	sweep := servingSweep{clock: clock, pass: outputs.pruneAfter(eng.Sweep, cfg.store)}
	next := sweep.runPass(ctx)
	if err := ctx.Err(); err != nil {
		return err
	}
	listener, err := listen(cfg.lock, cfg.socket)
	if err != nil {
		return err
	}
	handle := cfg.Handle
	var runs *runService
	if handle == nil {
		runs = cfg.runService(eng, backend)
		handle = (socketAPI{store: cfg.store, peerUID: peerUID, runs: runs}).handle
	}
	stopSweep := sweep.start(ctx, next)
	serveErr := slotsFor(cfg.Pool.Spec.Capacity).accept(ctx, listener, eng, handle)
	stopSweep()
	shutdownErr := cfg.shutdown(eng, hub)
	runs.waitDelivered(resultGrace)
	return errors.Join(serveErr, shutdownErr)
}

func (cfg runtimeConfig) shutdown(eng *engine.Engine, hub *channel.Hub) error {
	deadline := cfg.shutdownContext
	if deadline == nil {
		deadline = func() (context.Context, context.CancelFunc) {
			return context.WithTimeout(context.Background(), cmp.Or(cfg.grace, ShutdownGrace))
		}
	}
	ctx, cancel := deadline()
	defer cancel()
	hub.Seal()
	if err := eng.Shutdown(ctx); err != nil {
		return err
	}
	return hub.Close()
}

func newDocker(lock *session.Lock, hub *channel.Hub) Backend {
	stateDir := filepath.Join(filepath.Dir(lock.Dir()), ".runtime")
	return docker.New(docker.NewAPIReads(docker.CLI{}), docker.WithPoolLock(lock),
		docker.WithStateDir(stateDir), docker.WithEgressReadiness(hub.Wait))
}

func auditWriter(
	pool *poolconfig.Pool,
	layout session.Layout,
	lock *session.Lock,
) (*audit.Writer, error) {
	policy, err := pool.PolicyVersion()
	if err != nil {
		return nil, err
	}
	version, err := pool.ConfigVersion()
	if err != nil {
		return nil, err
	}
	store, err := audit.Open(cmp.Or(pool.Spec.Audit.Dir, layout.AuditDir()))
	if err != nil {
		return nil, err
	}
	host, err := audit.LoadOrCreateHostID(filepath.Join(filepath.Dir(lock.Dir()), ".host-id"))
	if err != nil {
		return nil, err
	}
	return audit.NewWriter(store, audit.WriterConfig{
		Pool: lock.Pool(), Host: host, PolicyVersion: policy, ConfigVersion: version,
	})
}
