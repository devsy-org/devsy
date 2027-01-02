package workspace

import (
	"context"
	"errors"
	"fmt"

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
		return errors.Join(err, fmt.Errorf(
			"run 'devsy workspace limit %s --off' to restore the network", id))
	}
	if err := setSSHAgentForwarding(target.client, "no"); err != nil {
		return fmt.Errorf("the workspace is limited, but SSH agent forwarding is still on: %w", err)
	}
	log.Infof("workspace %s is limited to %s", id, describeLimit(state))
	return nil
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
