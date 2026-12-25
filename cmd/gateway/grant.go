package gateway

import (
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/devsy-org/devsy/cmd/completion"
	"github.com/devsy-org/devsy/cmd/flags"
	cliflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/gateway"
	"github.com/devsy-org/devsy/internal/gateway/connector"
	"github.com/spf13/cobra"
)

type grantCmd struct {
	base

	name        string
	keyFile     string
	user        string
	expectedUID string
}

func newGrantCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	c := &grantCmd{base: base{globalFlags}}
	cmd := &cobra.Command{
		Use:   "grant WORKSPACE",
		Short: "Authorize one client public key for one workspace and user",
		Long: `Authorize one client public key for an existing workspace and a non-root
container user. The user must exist and resolve to a non-zero UID and GID; this
check starts the workspace if it is stopped. The key is active once the
workspace and the gateway are both enabled. The State line says what is still
off: run "devsy gateway enable WORKSPACE" for the workspace and "devsy gateway
start" for the gateway.`,
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: completion.WorkspaceCompleter(globalFlags),
		RunE: func(cobraCmd *cobra.Command, args []string) error {
			return c.run(cobraCmd, args[0])
		},
	}
	cliflags.Add(
		cmd,
		cliflags.String(&c.name, names.Name, "", "A label for this key, for example workstation"),
		cliflags.String(
			&c.keyFile,
			names.PublicKeyFile,
			"",
			"Path to the client's public key file",
		),
		cliflags.String(&c.user, names.User, "",
			"Container user to run as, default: the workspace's configured non-root user"),
		cliflags.String(&c.expectedUID, names.ExpectedUID, "",
			"Fail unless the workspace still has this UID").Hidden(),
	)

	return cmd
}

func (c *grantCmd) run(cmd *cobra.Command, workspaceID string) error {
	if c.name == "" || c.keyFile == "" {
		return fmt.Errorf("--%s and --%s are required", names.Name, names.PublicKeyFile)
	}
	key, err := readKeyFile(c.keyFile)
	if err != nil {
		return err
	}
	spec, err := c.buildSpec(cmd, workspaceID, key)
	if err != nil {
		return err
	}
	ctl, err := c.controller()
	if err != nil {
		return err
	}
	ctx, cancel := contextWithTimeout(cmd)
	defer cancel()
	out, err := ctl.Mutate(ctx, gateway.Mutation{Kind: gateway.MutAddGrant, Grant: &spec})
	if err != nil {
		return err
	}

	return c.renderGrant(cmd, ctl, *out.Result.Grant)
}

// buildSpec resolves the workspace and verifies the container account. The
// verification starts a stopped workspace, so it has no short timeout.
func (c *grantCmd) buildSpec(
	cmd *cobra.Command,
	workspaceID string,
	key gateway.ParsedKey,
) (gateway.GrantSpec, error) {
	contextName, err := c.contextName()
	if err != nil {
		return gateway.GrantSpec{}, err
	}
	ws, err := resolveWorkspace(contextName, workspaceID, c.expectedUID)
	if err != nil {
		return gateway.GrantSpec{}, err
	}
	identity, err := c.verify(cmd, contextName, ws.ID, ws.UID)
	if err != nil {
		return gateway.GrantSpec{}, err
	}

	return gateway.GrantSpec{
		Label: c.name, Context: contextName, WorkspaceUID: ws.UID, WorkspaceID: ws.ID,
		Identity: identity, PublicKey: key.Line,
	}, nil
}

func readKeyFile(path string) (gateway.ParsedKey, error) {
	f, err := os.Open(path) //nolint:gosec // the owner names their own public key file
	if err != nil {
		return gateway.ParsedKey{}, err
	}
	defer func() { _ = f.Close() }()

	return gateway.ReadPublicKey(f)
}

// verify resolves the account and checks it against the live container. The
// operation can take as long as a workspace start, so it has its own budget.
func (c *grantCmd) verify(
	cmd *cobra.Command,
	contextName, workspaceID, uid string,
) (gateway.Identity, error) {
	user := c.user
	if user == "" {
		user = connector.DefaultUser(contextName, workspaceID)
	}
	if user == "" {
		return gateway.Identity{}, errors.New(
			"the workspace has no non-root user configured; pass --user")
	}

	return connector.New().VerifyIdentity(cmd.Context(), contextName, uid, user)
}

func (c *grantCmd) renderGrant(cmd *cobra.Command, ctl *gateway.Controller, g gateway.Grant) error {
	p, err := ctl.Store.Load()
	if err != nil {
		return err
	}
	view := grantView(p, g)
	// A status error counts as not running, so the start step is not hidden.
	workerAlive := false
	if st, serr := ctl.Status(cmd.Context()); serr == nil {
		workerAlive = st.Alive
	}

	return c.render(cmd, view, func(w io.Writer) {
		_, _ = fmt.Fprintf(
			w,
			"Granted %s to key %s for %s/%s as %s (uid %d, gid %d).\n",
			view.ID,
			view.Fingerprint,
			view.Context,
			view.WorkspaceID,
			view.User,
			view.UID,
			view.GID,
		)
		_, _ = fmt.Fprintf(w, "State: %s\n", view.State)
		_, _ = fmt.Fprintln(w, "Verifying the account started the workspace if it was stopped.")
		_, _ = fmt.Fprintln(w, nextSteps(view, workerAlive))
	})
}

// nextSteps names only the commands the grant's state still needs. The enable
// command carries --context, so it targets the granted workspace and not a
// same-named one in the default context. An active grant still needs the start
// step when no worker runs, because the policy alone does not start one.
func nextSteps(v GrantView, workerAlive bool) string {
	enable := fmt.Sprintf("devsy gateway enable %s %s",
		names.FlagValue(names.Context, v.Context), v.WorkspaceID)
	config := "devsy gateway config " + v.ID
	switch v.State {
	case "active":
		if !workerAlive {
			return "Next: devsy gateway start, " + config
		}
		return "Next: " + config
	case "gateway-disabled":
		return "Next: devsy gateway start, " + config
	default:
		return "Next: " + enable + ", devsy gateway start, " + config
	}
}
