package isolation

import (
	"encoding/json"
	"fmt"
	"io"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/isolation"
	"github.com/devsy-org/devsy/internal/output"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/workspace"
	"github.com/spf13/cobra"
)

type report struct {
	Host      isolation.Host        `json:"host"`
	Providers []isolation.Candidate `json:"providers"`
	Strong    bool                  `json:"strong"`
}

func NewIsolationCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	command := &cobra.Command{
		Use:   "isolation",
		Short: "Check whether workspaces can run in microVMs",
	}
	command.AddCommand(&cobra.Command{
		Use:   "check",
		Short: "Check whether this computer can run a workspace with strong isolation",
		Args:  cobra.NoArgs,
		RunE: func(cobraCmd *cobra.Command, _ []string) error {
			return check(cobraCmd.OutOrStdout(), globalFlags)
		},
	})
	return command
}

func check(out io.Writer, globalFlags *flags.GlobalFlags) error {
	mode, err := output.ResolveMode(globalFlags.ResultFormat)
	if err != nil {
		return err
	}
	devsyConfig, err := config.LoadConfig(globalFlags.Context, globalFlags.Provider)
	if err != nil {
		return err
	}
	candidates, err := workspace.IsolationCandidates(devsyConfig)
	if err != nil {
		return err
	}
	result := newReport(isolation.CheckHost(), candidates)
	if mode == output.ModeJSON {
		return json.NewEncoder(out).Encode(result)
	}
	_, err = io.WriteString(out, result.message())
	return err
}

func newReport(host isolation.Host, candidates []isolation.Candidate) report {
	_, ready := isolation.Pick(candidates)
	if candidates == nil {
		candidates = []isolation.Candidate{}
	}
	return report{Host: host, Providers: candidates, Strong: host.Ready && ready}
}

func (r report) message() string {
	text := "This computer can run microVMs.\n"
	if !r.Host.Ready {
		text = fmt.Sprintf("This computer cannot run microVMs: %s.\n", r.Host.Reason)
	}
	for _, candidate := range r.Providers {
		state := "ready"
		if !candidate.Initialized {
			state = fmt.Sprintf("not ready, run 'devsy provider init %s'", candidate.Provider)
		}
		text += fmt.Sprintf("Provider %s (%s): %s\n", candidate.Provider, candidate.Runtime, state)
	}
	switch {
	case len(r.Providers) == 0:
		text += "No microVM provider is added. Run 'devsy provider add microsandbox'.\n"
	case r.Strong:
		text += "Start a workspace with 'devsy workspace up <source> --isolation strong'.\n"
	}
	return text
}
