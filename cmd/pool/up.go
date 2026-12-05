package pool

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/flags/names"
	"github.com/devsy-org/devsy/pkg/pool/daemon"
	"github.com/devsy-org/devsy/pkg/pool/poolconfig"
	"github.com/devsy-org/devsy/pkg/pool/provider/docker"
	"github.com/spf13/cobra"
)

func NewUpCmd() *cobra.Command {
	return newUpCmd(
		upOptions{goos: runtime.GOOS, query: docker.CLI{MaxOutput: 64 << 10}, run: daemon.Run},
	)
}

func newUpCmd(opts upOptions) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "up",
		Short: "Start a local agent workspace pool",
		Long: "Start a local agent workspace pool. Job submission is disabled unless both local flags are set.\n" +
			"Local runs require native Linux Docker, a clean checkout at the full spec.source.ref commit,\n" +
			"and preloaded workspace and sidecar images. The pool does not pass the checkout into the job.",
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
			return runPool(ctx, opts)
		},
	}
	cmd.Flags().StringVarP(&opts.file, names.File, "f", "pool.yaml", "Path to the pool file")
	cmd.Flags().
		StringVar(&opts.local.checkout, "local-checkout", "", "Staged checkout at spec.source.ref")
	cmd.Flags().
		StringVar(&opts.local.sidecar, "local-sidecar-image", "", "Preloaded egress sidecar image for local runs")
	return cmd
}

type upOptions struct {
	file, goos string
	query      docker.Runner
	run        func(context.Context, daemon.Config) error
	watchdog   shutdownWatchdog
	local      localRunOptions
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
	check, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if !hostSupportsEnforcement(check, opts.goos, opts.query) {
		return errors.New("a native Linux Docker daemon is required")
	}
	pool, err := poolconfig.Load(opts.file)
	if err != nil {
		return err
	}
	root, err := poolRoot()
	if err != nil {
		return err
	}
	prepare, err := opts.local.preparer(pool, opts.query)
	if err != nil {
		return err
	}
	err = opts.run(ctx, daemon.Config{Pool: pool, Root: root, PrepareRun: prepare})
	if _, ok := errors.AsType[*docker.CommandError](err); ok {
		return errors.New("pool Docker operation failed")
	}
	return err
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
