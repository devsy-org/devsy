package main

import (
	"errors"
	"os"
	"strconv"

	"github.com/spf13/cobra"
)

var errSentinelDisabled = errors.New(
	"the sentinel runs only on GitHub Actions Windows runners",
)

// sentinelArgs builds the command line that startSentinel runs detached.
func sentinelArgs(cfg SetupConfig, parentPID int, runnerTemp string) []string {
	return []string{
		"sentinel",
		"--parent-pid", strconv.Itoa(parentPID),
		"--deadline", (cfg.BootstrapTimeout + sentinelMargin).String(),
		"--evidence", sentinelEvidencePath(runnerTemp),
		"--podman-path", cfg.PodmanPath,
		"--github-step-summary", cfg.GitHubStepSummaryPath,
	}
}

// newSentinelCommand is the detached watcher that setup starts on Windows.
func newSentinelCommand() *cobra.Command {
	var cfg sentinelConfig
	cmd := &cobra.Command{
		Use:    "sentinel",
		Short:  "Stop a Windows podman setup that outlives its deadline",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			if !sentinelEnabled(os.Getenv) {
				return errSentinelDisabled
			}
			host, err := newSentinelHost()
			if err != nil {
				return err
			}
			logger := newLogger()
			cfg.SelfPID = os.Getpid()
			watcher := &sentinel{
				host:   host,
				runner: &ExecRunner{Log: logger},
				files:  osFileSystem{},
				log:    logger,
				cfg:    cfg,
			}
			if code := watcher.run(); code != 0 {
				os.Exit(code)
			}
			return nil
		},
	}
	flags := cmd.Flags()
	flags.IntVar(&cfg.ParentPID, "parent-pid", 0, "process to watch")
	flags.DurationVar(&cfg.Deadline, "deadline", 0, "how long the process may run")
	flags.StringVar(&cfg.EvidencePath, "evidence", "", "file that receives the evidence")
	flags.StringVar(&cfg.PodmanPath, "podman-path", "", "Podman executable path")
	flags.StringVar(&cfg.SummaryPath, "github-step-summary", "", "GitHub Actions step summary file")
	_ = cmd.MarkFlagRequired("parent-pid")
	_ = cmd.MarkFlagRequired("deadline")
	return cmd
}
