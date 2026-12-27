package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/gateway"
	"github.com/devsy-org/devsy/internal/output"
	"github.com/devsy-org/devsy/internal/table"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/spf13/cobra"
)

const requestTimeout = 30 * time.Second

// base holds what every gateway command shares.
type base struct {
	*flags.GlobalFlags
}

func (b base) controller() (*gateway.Controller, error) {
	store, err := gateway.OpenDefault()
	if err != nil {
		return nil, err
	}

	return &gateway.Controller{Store: store}, nil
}

// configuredController returns nil when the gateway was never configured, so
// read-only commands leave no directory behind on such a host.
func (b base) configuredController() (*gateway.Controller, error) {
	store, err := gateway.OpenIfConfigured()
	if err != nil || store == nil {
		return nil, err
	}

	return &gateway.Controller{Store: store}, nil
}

// contextName is the explicit --context, else the default context.
func (b base) contextName() (string, error) {
	cfg, err := config.LoadConfig(b.Context, "")
	if err != nil {
		return "", err
	}

	return cfg.DefaultContext, nil
}

func (b base) mode() (string, error) { return output.ResolveMode(b.ResultFormat) }

// render writes v as JSON in json mode, else runs plain.
func (b base) render(cmd *cobra.Command, v any, plain func(w io.Writer)) error {
	mode, err := b.mode()
	if err != nil {
		return err
	}
	w := cmd.OutOrStdout()
	if mode == output.ModeJSON {
		return writeJSON(w, v)
	}
	plain(w)

	return nil
}

func writeJSON(w io.Writer, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(w, string(data))

	return err
}

// GrantView is the stable output form of a grant. It never carries key
// material beyond the public fingerprint.
type GrantView struct {
	ID           string `json:"id"`
	Label        string `json:"label"`
	Context      string `json:"context"`
	WorkspaceID  string `json:"workspaceId"`
	WorkspaceUID string `json:"workspaceUid"`
	User         string `json:"user"`
	UID          int    `json:"uid"`
	GID          int    `json:"gid"`
	Fingerprint  string `json:"fingerprint"`
	State        string `json:"state"`
	CreatedAt    string `json:"createdAt"`
}

func grantView(p *gateway.Policy, g gateway.Grant) GrantView {
	return GrantView{
		ID: g.ID, Label: g.Label, Context: g.Context, WorkspaceID: g.WorkspaceID,
		WorkspaceUID: g.WorkspaceUID, User: g.RunAsUser, UID: g.UID, GID: g.GID,
		Fingerprint: g.Fingerprint, State: grantState(p, g),
		CreatedAt: g.CreatedAt.Format(time.RFC3339),
	}
}

// grantState explains why a grant does or does not admit connections.
func grantState(p *gateway.Policy, g gateway.Grant) string {
	switch {
	case g.Revoked:
		return "revoked"
	case !g.Enabled:
		return "disabled"
	}
	w, ok := p.FindWorkspace(g.Context, g.WorkspaceUID)
	if !ok || !w.Enabled {
		return "workspace-disabled"
	}
	if !p.Gateway.Enabled {
		return "gateway-disabled"
	}

	return "active"
}

func printGrantTable(w io.Writer, views []GrantView) {
	rows := make([][]string, 0, len(views))
	for _, v := range views {
		rows = append(rows, []string{
			v.ID, v.Label, v.Context + "/" + v.WorkspaceID, v.User, v.Fingerprint, v.State,
		})
	}
	_, _ = fmt.Fprintln(w, table.Render(
		[]string{"ID", "Label", "Workspace", "User", "Fingerprint", "State"}, rows))
}

// slug lowercases s into a safe ssh Host alias fragment.
func slug(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case b.Len() > 0 && !strings.HasSuffix(b.String(), "-"):
			b.WriteByte('-')
		}
	}

	return strings.Trim(b.String(), "-")
}

func contextWithTimeout(cmd *cobra.Command) (context.Context, context.CancelFunc) {
	return context.WithTimeout(cmd.Context(), requestTimeout)
}
