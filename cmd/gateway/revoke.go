package gateway

import (
	"fmt"
	"io"
	"strings"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/gateway"
	"github.com/spf13/cobra"
)

type revokeCmd struct{ base }

func newRevokeCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	c := &revokeCmd{base{globalFlags}}

	return &cobra.Command{
		Use:   "revoke GRANT_ID",
		Short: "Permanently revoke one grant and close its live sessions",
		Long: `Permanently disable one grant. Every live connection under it is closed and
the running gateway acknowledges the new policy generation. Authorizing the
same key again creates a new grant with a new ID. Processes a guest already
started inside the container keep running.`,
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: grantCompleter(),
		RunE: func(cobraCmd *cobra.Command, args []string) error {
			return c.run(cobraCmd, args[0])
		},
	}
}

// RevokeResult is the stable output form of `gateway revoke`.
type RevokeResult struct {
	GrantID           string `json:"grantId"`
	AppliedBy         string `json:"appliedBy"`
	AppliedGeneration uint64 `json:"appliedGeneration"`
	PolicyGeneration  uint64 `json:"policyGeneration"`
}

func (c *revokeCmd) run(cmd *cobra.Command, grantID string) error {
	ctl, err := c.controller()
	if err != nil {
		return err
	}
	ctx, cancel := contextWithTimeout(cmd)
	defer cancel()
	out, err := ctl.Mutate(ctx, gateway.Mutation{Kind: gateway.MutRevokeGrant, GrantID: grantID})
	if err != nil {
		return err
	}
	res := RevokeResult{
		GrantID: grantID, AppliedBy: appliedBy(out),
		AppliedGeneration: out.Applied, PolicyGeneration: out.PolicyGeneration,
	}

	return c.render(cmd, res, func(w io.Writer) { printRevoke(w, res) })
}

func printRevoke(w io.Writer, r RevokeResult) {
	if r.AppliedBy == appliedByWorker {
		_, _ = fmt.Fprintf(
			w,
			"Revoked %s. Live sessions are closed; the gateway enforces generation %d.\n",
			r.GrantID,
			r.AppliedGeneration,
		)

		return
	}
	_, _ = fmt.Fprintf(
		w,
		"Revoked %s. The gateway is not running, so no sessions were open.\n",
		r.GrantID,
	)
}

// grantCompleter completes grant IDs from the saved policy without creating
// anything on a host that does not use the gateway.
func grantCompleter() func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
	return func(_ *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		if len(args) > 0 {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		store, err := gateway.OpenIfConfigured()
		if err != nil || store == nil {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		p, err := store.Load()
		if err != nil {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		var ids []string
		for _, g := range p.Grants {
			if !g.Revoked && strings.HasPrefix(g.ID, toComplete) {
				ids = append(ids, g.ID+"\t"+g.Label)
			}
		}

		return ids, cobra.ShellCompDirectiveNoFileComp
	}
}
