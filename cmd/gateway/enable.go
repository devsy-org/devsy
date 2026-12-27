package gateway

import (
	"fmt"
	"io"

	"github.com/devsy-org/devsy/cmd/completion"
	"github.com/devsy-org/devsy/cmd/flags"
	cliflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/gateway"
	"github.com/spf13/cobra"
)

type enableCmd struct {
	base

	enable      bool
	expectedUID string
}

// newEnableCmd builds `enable` (true) or `disable` (false).
func newEnableCmd(globalFlags *flags.GlobalFlags, enable bool) *cobra.Command {
	c := &enableCmd{base: base{globalFlags}, enable: enable}
	use, short, long := "disable WORKSPACE", "Turn remote access off for a workspace",
		"Reject every grant of the workspace and close its live sessions. Grants are kept."
	if enable {
		use, short, long = "enable WORKSPACE", "Turn remote access on for a workspace",
			"Admit the still-valid grants of the workspace. A revoked key is never restored."
	}

	cmd := &cobra.Command{
		Use:               use,
		Short:             short,
		Long:              long,
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: completion.WorkspaceCompleter(globalFlags),
		RunE: func(cobraCmd *cobra.Command, args []string) error {
			return c.run(cobraCmd, args[0])
		},
	}
	cliflags.Add(cmd, cliflags.String(&c.expectedUID, names.ExpectedUID, "",
		"Fail unless the workspace still has this UID").Hidden())

	return cmd
}

// AccessResult is the stable output form of enable and disable.
type AccessResult struct {
	Context          string `json:"context"`
	WorkspaceID      string `json:"workspaceId"`
	WorkspaceUID     string `json:"workspaceUid"`
	Enabled          bool   `json:"enabled"`
	AppliedBy        string `json:"appliedBy"`
	AppliedGen       uint64 `json:"appliedGeneration"`
	PolicyGeneration uint64 `json:"policyGeneration"`
}

func (c *enableCmd) run(cmd *cobra.Command, workspaceID string) error {
	contextName, err := c.contextName()
	if err != nil {
		return err
	}
	ws, err := resolveWorkspace(contextName, workspaceID, c.expectedUID)
	if err != nil {
		return err
	}
	ctl, err := c.controller()
	if err != nil {
		return err
	}
	ctx, cancel := contextWithTimeout(cmd)
	defer cancel()
	out, err := ctl.Mutate(ctx, gateway.Mutation{
		Kind: gateway.MutSetWorkspace, Context: contextName,
		WorkspaceUID: ws.UID, Enabled: c.enable,
	})
	if err != nil {
		return err
	}
	res := AccessResult{
		Context: contextName, WorkspaceID: ws.ID, WorkspaceUID: ws.UID, Enabled: c.enable,
		AppliedBy: appliedBy(out), AppliedGen: out.Applied, PolicyGeneration: out.PolicyGeneration,
	}

	return c.render(cmd, res, func(w io.Writer) { printAccess(w, res) })
}

const appliedByWorker = "worker"

func appliedBy(out gateway.Outcome) string {
	if out.ViaWorker {
		return appliedByWorker
	}

	return "policy-file"
}

func printAccess(w io.Writer, r AccessResult) {
	state := "disabled"
	if r.Enabled {
		state = "enabled"
	}
	_, _ = fmt.Fprintf(w, "Remote access %s for %s/%s.\n", state, r.Context, r.WorkspaceID)
	if r.AppliedBy == appliedByWorker {
		_, _ = fmt.Fprintf(w, "The running gateway enforces policy generation %d.\n", r.AppliedGen)

		return
	}
	_, _ = fmt.Fprintln(w, "The gateway is not running; the change applies on start.")
}
