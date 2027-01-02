package workspace

import (
	"context"
	"errors"
	"fmt"

	"github.com/devsy-org/devsy/cmd/internal/secretstore"
	"github.com/devsy-org/devsy/internal/netlimit"
	"github.com/devsy-org/devsy/internal/pool/egress"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/log"
	workspace2 "github.com/devsy-org/devsy/pkg/workspace"
)

type sandboxChange struct {
	sandbox *workspace2.Sandbox
	state   *netlimit.State
	routes  []egress.Route
}

func (cmd *LimitCmd) applySandbox(
	ctx context.Context,
	target limitTarget,
	change sandboxChange,
) error {
	sandbox, state, routes := change.sandbox, change.state, change.routes
	state.Sandbox = true
	contextName, id := target.client.Context(), target.client.Workspace()
	if err := state.Save(contextName, id); err != nil {
		return err
	}
	if target.state == nil {
		log.Info("restarting the sandbox without a network; running processes stop")
	}
	if err := sandbox.Limit(ctx, state, routes); err != nil {
		return cmd.abandonSandboxLimit(ctx, target, sandbox, err)
	}
	if err := setSSHAgentForwarding(target.client, "no"); err != nil {
		return fmt.Errorf("the workspace is limited, but SSH agent forwarding is still on: %w", err)
	}
	log.Infof("workspace %s is limited to %s", id, describeLimit(state))
	return nil
}

// A first limit that fails is undone, so status never claims a limit that is
// not there. A failed change to an existing limit puts the previous one back.
func (cmd *LimitCmd) abandonSandboxLimit(
	ctx context.Context,
	target limitTarget,
	sandbox *workspace2.Sandbox,
	cause error,
) error {
	id := target.client.Workspace()
	recovery := fmt.Errorf("run 'devsy workspace limit %s --off' to restore the network", id)
	if target.state != nil {
		if err := restoreSandboxLimit(context.WithoutCancel(ctx), target, sandbox); err != nil {
			return errors.Join(cause, err, recovery)
		}
		return fmt.Errorf("the previous limit is still in place: %w", cause)
	}
	if err := sandbox.Lift(context.WithoutCancel(ctx)); err != nil {
		return errors.Join(cause, err, recovery)
	}
	return errors.Join(cause, netlimit.Forget(target.client.Context(), id))
}

func restoreSandboxLimit(
	ctx context.Context,
	target limitTarget,
	sandbox *workspace2.Sandbox,
) error {
	contextName, id := target.client.Context(), target.client.Workspace()
	routes, err := netlimit.Routes(target.state.Keys,
		secretstore.LimitKeys(target.config, contextName))
	if err != nil {
		return err
	}
	if err := target.state.Save(contextName, id); err != nil {
		return err
	}
	return sandbox.Limit(ctx, target.state, routes)
}

func (cmd *LimitCmd) removeSandbox(ctx context.Context, target limitTarget) error {
	id := target.client.Workspace()
	sandbox, err := workspace2.FindSandbox(ctx, target.client)
	if err != nil {
		return err
	}
	if sandbox == nil {
		return errors.New("the limited sandbox can no longer be found")
	}
	log.Info("restarting the sandbox with its network; running processes stop")
	if err := sandbox.Lift(ctx); err != nil {
		return err
	}
	if err := netlimit.Forget(target.client.Context(), id); err != nil {
		return err
	}
	if target.config.ContextOptionBool(config.ContextOptionSSHAgentForwarding) {
		if err := setSSHAgentForwarding(target.client, "yes"); err != nil {
			log.Warnf("restore SSH agent forwarding: %v", err)
		}
	}
	log.Infof("workspace %s is no longer limited", id)
	return nil
}
