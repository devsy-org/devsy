package pool

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/pool/daemon"
	"github.com/devsy-org/devsy/internal/pool/egress"
	"github.com/devsy-org/devsy/internal/pool/poolconfig"
	"github.com/devsy-org/devsy/internal/pool/provider/docker"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/spf13/cobra"
)

func NewUpCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	return newUpCmd(
		upOptions{
			goos: runtime.GOOS, query: docker.CLI{MaxOutput: 64 << 10}, run: daemon.Run,
			prepare: prepareLocalRuns,
			routes: func(
				ctx context.Context, pool *poolconfig.Pool,
			) (map[string]egress.Route, error) {
				return resolveRoutes(ctx, pool, globalFlags.Context)
			},
		},
	)
}

func newUpCmd(opts upOptions) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "up",
		Short: "Start an agent workspace pool",
		Long: "Start a local agent workspace pool on native Linux Docker.\n\n" +
			"The pool clones spec.source at spec.source.ref, builds its devcontainer and copies the\n" +
			"checkout into the workspace image. Image builds and create commands have normal network\n" +
			"access, so use only commits you trust. Jobs are limited to spec.egress.\n\n" +
			"An inject credential stays outside the workspace. An agent that lists it gets the URL\n" +
			"of a route that adds the key to each request, through {{route.<name>}} in its env.",
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			signals, stop := signal.NotifyContext(
				context.Background(),
				os.Interrupt,
				syscall.SIGTERM,
			)
			defer stop()
			ctx, cancel := context.WithCancel(cmd.Context())
			defer cancel()
			disarm := opts.watchdog.arm(signals, stop, cancel)
			defer disarm()
			opts.log = cmd.ErrOrStderr()
			return runPool(ctx, opts)
		},
	}
	cmd.Flags().StringVarP(&opts.file, names.File, "f", "pool.yaml", "Path to the pool file")
	cmd.Flags().
		StringVar(&opts.local.checkout, "local-checkout", "",
			"Clone this local repository in place of spec.source.repo; spec.source.ref is read from it")
	cmd.Flags().
		StringVar(&opts.local.sidecar, "local-sidecar-image", "",
			"Use this egress sidecar image in place of building one")
	return cmd
}

type upOptions struct {
	file, goos string
	query      docker.Runner
	run        func(context.Context, daemon.Config) error
	watchdog   shutdownWatchdog
	local      localRunOptions
	log        io.Writer
	prepare    func(context.Context, localRunOptions, prepareRequest) (prepareRun, error)
	routes     func(context.Context, *poolconfig.Pool) (map[string]egress.Route, error)
}

type shutdownWatchdog struct {
	after func(time.Duration, func()) func()
	exit  func(int)
}

func (w shutdownWatchdog) arm(signals context.Context, restore, cancel context.CancelFunc) func() {
	if w.after == nil {
		w.after = func(d time.Duration, call func()) func() {
			timer := time.AfterFunc(d, call)
			return func() { timer.Stop() }
		}
	}
	if w.exit == nil {
		w.exit = os.Exit
	}
	var decided atomic.Bool
	disarm := make(chan func(), 1)
	stop := context.AfterFunc(signals, func() {
		restore()
		disarm <- w.after(daemon.ShutdownGrace+time.Second, func() {
			if decided.CompareAndSwap(false, true) {
				w.exit(1)
			}
		})
		cancel()
	})
	return func() {
		decided.CompareAndSwap(false, true)
		if !stop() {
			(<-disarm)()
		}
	}
}

func runPool(ctx context.Context, opts upOptions) error {
	pool, loadErr := loadPool(opts.file)
	if _, err := os.Stat(opts.file); err == nil && loadErr != nil {
		return loadErr
	}
	if loadErr == nil && pool.Spec.Provider.Name == kubernetesName {
		return runClusterPool(ctx, opts, pool)
	}
	return runDockerPool(ctx, opts, pool, loadErr)
}

func runDockerPool(
	ctx context.Context, opts upOptions, pool *poolconfig.Pool, loadErr error,
) error {
	check, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if !hostSupportsEnforcement(check, opts.goos, opts.query) {
		return errors.New("a native Linux Docker daemon is required")
	}
	if loadErr != nil {
		return loadErr
	}
	root, err := poolRoot()
	if err != nil {
		return err
	}
	if pool.Spec.Provider.Name != "docker" {
		return errors.New("pool up requires the docker provider")
	}
	config, err := opts.daemonConfig(ctx, pool, root)
	if err != nil {
		return err
	}
	err = opts.run(ctx, config)
	if _, ok := errors.AsType[*docker.CommandError](err); ok {
		return errors.New("pool Docker operation failed")
	}
	return err
}

func (o upOptions) daemonConfig(
	ctx context.Context, pool *poolconfig.Pool, root string,
) (cfg daemon.Config, err error) {
	cfg = daemon.Config{Pool: pool, Root: root}
	if o.routes != nil {
		if cfg.Routes, err = o.routes(ctx, pool); err != nil {
			return cfg, err
		}
	}
	if o.prepare != nil {
		cfg.PrepareRun, err = o.prepare(ctx, o.local,
			prepareRequest{pool: pool, root: root, log: o.log})
	}
	return cfg, err
}

func poolRoot() (string, error) {
	home, err := config.NewReadOnlyPathManager().DataDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "pools"), nil
}

var vmDocker = regexp.MustCompile(
	`(?i)\b(docker[ -]desktop|desktop-linux|orbstack|colima|lima|linuxkit|rancher-desktop)\b|/\.docker/desktop/`,
)

// hostSupportsEnforcement classifies the host and daemon without creating
// resources. The sidecar's readiness handshake is the proof of connectivity.
func hostSupportsEnforcement(ctx context.Context, goos string, query docker.Runner) bool {
	if goos != "linux" {
		return false
	}
	endpoint, err := docker.LocalEndpoint(ctx, query)
	if err != nil || vmDocker.MatchString(endpoint) {
		return false
	}
	const format = `{"OSType":{{json .OSType}},"OperatingSystem":{{json .OperatingSystem}},"Name":{{json .Name}}}`
	raw, err := query.Run(ctx, "info", "--format", format)
	var info struct{ OSType, OperatingSystem, Name string }
	return err == nil && json.Unmarshal(raw, &info) == nil && info.OSType == "linux" &&
		info.OperatingSystem != "" && !vmDocker.MatchString(info.OperatingSystem+" "+info.Name)
}
