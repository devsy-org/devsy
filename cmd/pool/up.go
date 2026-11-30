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
		Use:          "up",
		Short:        "Start a local agent workspace pool",
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			return runPool(ctx, opts)
		},
	}
	cmd.Flags().StringVarP(&opts.file, names.File, "f", "pool.yaml", "Path to the pool file")
	return cmd
}

type upOptions struct {
	file, goos string
	query      docker.Runner
	run        func(context.Context, daemon.Config) error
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
	home, err := config.NewReadOnlyPathManager().DataDir()
	if err != nil {
		return err
	}
	err = opts.run(ctx, daemon.Config{Pool: pool, Root: filepath.Join(home, "pools")})
	if _, ok := errors.AsType[*docker.CommandError](err); ok {
		return errors.New("pool Docker operation failed")
	}
	return err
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
