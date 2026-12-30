package goal

import (
	"context"
	"fmt"

	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/netlimit"
)

func (w *WorkspaceSpec) limited() bool {
	return w != nil && (len(w.Keys) > 0 || len(w.AllowHosts) > 0)
}

func limitProblem(task Task) string {
	if !task.Workspace.limited() {
		return ""
	}
	if task.Workspace.AgentsOnHost {
		return "keys and allowed hosts limit the agents' workspaces; agents on this machine have none"
	}
	if _, err := netlimit.ParseHosts(task.Workspace.AllowHosts); err != nil {
		return err.Error()
	}
	keys, err := netlimit.ParseKeys(task.Workspace.Keys)
	if err != nil {
		return err.Error()
	}
	held := netlimit.State{Keys: keys}
	for _, name := range task.PassEnv {
		if held.Covers(name) {
			return fmt.Sprintf("the limit already holds that key for the agents; leave out %s %s",
				names.Flag(names.PassEnv), name)
		}
	}
	return ""
}

func (l *loop) limitArgs(workspace string) []string {
	args := []string{workspaceCommand, "limit", workspace}
	for _, key := range l.task.Workspace.Keys {
		args = append(args, "--key", key)
	}
	for _, host := range l.task.Workspace.AllowHosts {
		args = append(args, "--allow-host", host)
	}
	return args
}

func (s session) startPlannerWorkspace(ctx context.Context) error {
	res, err := s.step(ctx, "up", agentTimeout, s.l.upArgs(s.dir, s.workspace)...)
	if err != nil {
		return err
	}
	if res.Exit != 0 {
		return fmt.Errorf("the planner's workspace did not start: %s", res.lastLine())
	}
	return s.limit(ctx)
}

func (s session) limit(ctx context.Context) error {
	if !s.l.task.Workspace.limited() {
		return nil
	}
	res, err := s.step(ctx, "limit", agentTimeout, s.l.limitArgs(s.workspace)...)
	if err != nil {
		return err
	}
	if res.Exit != 0 {
		return fmt.Errorf("the agent's workspace could not be limited: %s", res.lastLine())
	}
	return nil
}
