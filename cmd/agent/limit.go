package agent

import (
	"fmt"

	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/netlimit"
	workspace2 "github.com/devsy-org/devsy/pkg/workspace"
)

func (c *client) heldKeys(workspace string, passEnv []string) ([]string, error) {
	state, err := netlimit.Load(c.context, workspace2.ResolveID(workspace))
	if err != nil || state == nil {
		return nil, err
	}
	for _, name := range passEnv {
		if state.Covers(name) {
			return nil, fmt.Errorf(
				"%s already holds that key for the agent; leave out %s %s",
				workspace, names.Flag(names.PassEnv), name)
		}
	}
	var held []string
	for _, key := range state.Keys {
		held = append(held, key.Variable())
	}
	return held, nil
}
