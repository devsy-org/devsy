package mcp

import (
	"context"
	"os"
	"time"

	"github.com/devsy-org/devsy/cmd/flags"
	workspacecmd "github.com/devsy-org/devsy/cmd/workspace"
	"github.com/devsy-org/devsy/internal/activity"
	cliflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/version"
	"github.com/devsy-org/devsy/pkg/log"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"
)

// ServeCmd holds configuration for `devsy mcp serve`.
type ServeCmd struct {
	*flags.GlobalFlags

	ExecTimeoutDefault time.Duration
	ExecTimeoutMax     time.Duration
	ExecOutputCap      int
	MaxConcurrentOps   int

	AllowTrustRepository bool

	opSem *opSemaphore
}

// NewServeCmd builds the `serve` subcommand.
func NewServeCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	cmd := &ServeCmd{GlobalFlags: globalFlags}
	cobraCmd := &cobra.Command{
		Use:   "serve",
		Short: "Run an MCP server over stdio",
		Args:  cobra.NoArgs,
		RunE: func(cobraCmd *cobra.Command, _ []string) error {
			return cmd.Run(cobraCmd.Context())
		},
	}
	cliflags.Add(
		cobraCmd,
		cliflags.Duration(
			&cmd.ExecTimeoutDefault,
			names.ExecTimeoutDefault,
			5*time.Minute,
			"Default timeout for workspace_exec calls",
		),
		cliflags.Duration(
			&cmd.ExecTimeoutMax,
			names.ExecTimeoutMax,
			30*time.Minute,
			"Maximum timeout for workspace_exec calls (caller values are clamped)",
		),
		cliflags.Int(
			&cmd.ExecOutputCap,
			names.ExecOutputCap,
			100*1024,
			"Per-stream byte cap for workspace_exec output; excess is replaced with a truncation marker",
		),
		cliflags.Int(
			&cmd.MaxConcurrentOps,
			names.MaxConcurrentOps,
			8,
			"Maximum number of concurrent workspace exec, create, start, reproduce and "+
				"comparison matrix operations; excess calls wait for a free slot",
		),
		cliflags.Bool(
			&cmd.AllowTrustRepository,
			names.AllowTrustRepository,
			false,
			"Let the reproduce tool trust repositories, so their dev container "+
				"settings can reach this machine",
		),
	)
	return cobraCmd
}

// Run wires up the MCP server and serves over stdio until ctx is cancelled.
func (cmd *ServeCmd) Run(ctx context.Context) error {
	log.Debugf("starting MCP server (timeout default=%s max=%s cap=%dB maxops=%d)",
		cmd.ExecTimeoutDefault, cmd.ExecTimeoutMax, cmd.ExecOutputCap, cmd.MaxConcurrentOps)

	// Reserve real stdout for the JSON-RPC frame; redirect os.Stdout to stderr
	// so any stray write elsewhere in the process can't corrupt the transport.
	realStdout := os.Stdout
	os.Stdout = os.Stderr
	defer func() { os.Stdout = realStdout }()

	activity.SetDefaultActor(activity.Actor{Type: activity.ActorAgent, Name: "mcp"})

	transport := &sdkmcp.IOTransport{
		Reader: os.Stdin,
		Writer: realStdout,
	}

	server := sdkmcp.NewServer(&sdkmcp.Implementation{
		Name:    "devsy",
		Version: version.GetVersion(),
	}, nil)

	cmd.opSem = newOpSemaphore(cmd.MaxConcurrentOps)
	cmd.registerTools(server, cmd.opSem)

	sweepCtx, stopSweep := context.WithCancel(ctx)
	swept := make(chan struct{})
	go func() {
		defer close(swept)
		sweepExpiredWorkspaces(sweepCtx, cmd.GlobalFlags, expirySweepInterval)
	}()
	defer func() {
		stopSweep()
		<-swept
	}()

	return server.Run(ctx, transport)
}

const expirySweepInterval = time.Minute

func sweepExpiredWorkspaces(ctx context.Context, g *flags.GlobalFlags, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if _, err := workspacecmd.PruneExpired(
			ctx,
			g,
			workspacecmd.PruneOptions{},
		); err != nil &&
			ctx.Err() == nil {
			log.Warnf("prune expired workspaces: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (cmd *ServeCmd) registerTools(s *sdkmcp.Server, sem *opSemaphore) {
	registerWorkspaceTools(s, cmd.GlobalFlags, sem)
	registerExecTool(s, cmd, sem)
	registerProviderTools(s, cmd.GlobalFlags)
	registerTaskTools(s)
	registerStartupPlan(s)
	registerSetupRunsTool(s, cmd.GlobalFlags)
	registerSetupLogsTool(s, cmd.GlobalFlags)
	registerSetupStatus(s, cmd.GlobalFlags)
	registerReproTool(s, cmd, sem)
	registerCompareTools(s, cmd)
	registerCompareMatrix(s, cmd, sem)
	registerLandTool(s, cmd)
	registerAgentTools(s, cmd)
	registerGoalVerification(s)
	registerDesktopTools(s, cmd.GlobalFlags)
}
