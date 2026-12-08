package gateway

import (
	"errors"
	"fmt"
	"io"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/gateway"
	"github.com/spf13/cobra"
)

type listCmd struct{ base }

func newListCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	c := &listCmd{base{globalFlags}}

	return &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List grants",
		Args:    cobra.NoArgs,
		RunE:    func(cobraCmd *cobra.Command, _ []string) error { return c.run(cobraCmd) },
	}
}

// ListView is the stable output form of `gateway list`.
type ListView struct {
	Gateway GatewayView  `json:"gateway"`
	Grants  []GrantView  `json:"grants"`
	Access  []AccessView `json:"workspaces"`
}

// AccessView is one workspace access switch.
type AccessView struct {
	Context      string `json:"context"`
	WorkspaceUID string `json:"workspaceUid"`
	Enabled      bool   `json:"enabled"`
}

func (c *listCmd) run(cmd *cobra.Command) error {
	p, err := c.loadPolicy()
	if err != nil {
		return err
	}
	view := buildListView(p)

	return c.render(cmd, view, func(w io.Writer) {
		if len(view.Grants) == 0 {
			_, _ = fmt.Fprintln(w, "No grants. Create one with: devsy gateway grant WORKSPACE")

			return
		}
		printGrantTable(w, view.Grants)
	})
}

// loadPolicy returns the saved policy, or an empty one on a host that never
// configured the gateway. It creates nothing on disk.
func (c *listCmd) loadPolicy() (*gateway.Policy, error) {
	ctl, err := c.configuredController()
	if err != nil {
		return nil, err
	}
	if ctl == nil {
		return gateway.NewPolicy()
	}
	p, err := ctl.Store.Load()
	if errors.Is(err, gateway.ErrNoPolicy) {
		return gateway.NewPolicy()
	}

	return p, err
}

func buildListView(p *gateway.Policy) ListView {
	view := ListView{Gateway: gatewayView(p), Grants: []GrantView{}, Access: []AccessView{}}
	for _, g := range p.Grants {
		view.Grants = append(view.Grants, grantView(p, g))
	}
	for _, w := range p.Workspaces {
		view.Access = append(view.Access, AccessView{
			Context: w.Context, WorkspaceUID: w.WorkspaceUID, Enabled: w.Enabled,
		})
	}

	return view
}
