package cliruntime

import (
	"errors"
	"os"
	"testing"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/telemetry"
	"github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const panicOutcome = "panic"

type countingCollector struct{ recorded int }

func (c *countingCollector) RecordCLI(error)                      { c.recorded++ }
func (c *countingCollector) RecordWorkspaceGauge(int)             {}
func (c *countingCollector) SetClient(client.BaseWorkspaceClient) {}
func (c *countingCollector) Flush()                               {}

func TestTelemetryOptOutCoversEveryOutcome(t *testing.T) {
	outcomes := map[string]Program{
		"success":    {},
		panicOutcome: {},
		"host reexec failure": {
			HostReexec: func() (bool, error) { return false, errors.New("reexec failed") },
		},
	}
	for name, program := range outcomes {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, 1, runWithTelemetry(t, program, name == panicOutcome, false))
		})
		t.Run(name+" opted out", func(t *testing.T) {
			assert.Zero(t, runWithTelemetry(t, program, name == panicOutcome, true))
		})
	}
}

func runWithTelemetry(t *testing.T, program Program, panics, optedOut bool) int {
	t.Helper()
	t.Setenv(config.EnvHome, t.TempDir())
	if optedOut {
		devsyConfig, err := config.LoadConfig("", "")
		require.NoError(t, err)
		devsyConfig.Current().Options = map[string]config.OptionValue{
			config.ContextOptionTelemetry: {Value: config.BoolFalse},
		}
		require.NoError(t, config.SaveConfig(devsyConfig))
	}

	collector := &countingCollector{}
	previousBootstrap, previousArgs := bootstrapCLI, os.Args
	bootstrapCLI = func(*cobra.Command) telemetry.CLICollector { return collector }
	os.Args = []string{"devsy"}
	t.Cleanup(func() { bootstrapCLI, os.Args = previousBootstrap, previousArgs })

	program.PathManager = DefaultPathManager
	program.Build = func() (*cobra.Command, *flags.GlobalFlags) {
		root := &cobra.Command{Use: "devsy", Run: func(*cobra.Command, []string) {
			if panics {
				panic("boom")
			}
		}}
		root.SetArgs(nil)
		return root, &flags.GlobalFlags{}
	}
	Run(program)
	return collector.recorded
}
