package workspace

import (
	"fmt"
	"path"
	"slices"
	"strings"
)

var idleCommands = []string{
	"/sbin/docker-init",
	"sleep ",
	"/bin/sh -c echo Container started",
}

func userProcesses(processes []string) []string {
	var user []string
	for _, process := range processes {
		fields := strings.Fields(process)
		if len(fields) < 2 {
			continue
		}
		command := strings.Join(fields[1:], " ")
		if !idleCommand(command) {
			user = append(user, command)
		}
	}
	return user
}

func idleCommand(command string) bool {
	if devsyCommand(strings.Fields(command)) {
		return true
	}
	for _, prefix := range idleCommands {
		if strings.HasPrefix(command, prefix) {
			return true
		}
	}
	return false
}

var devsySubcommands = []string{"internal", "helper"}

func devsyCommand(fields []string) bool {
	for i := 0; i+1 < len(fields); i++ {
		name := path.Base(strings.Trim(fields[i], "'\""))
		if strings.HasPrefix(name, "devsy") &&
			slices.Contains(devsySubcommands, fields[i+1]) {
			return true
		}
	}
	return false
}

const agentSupervisor = " internal agent-task supervise "

func agentTasks(processes []string) []string {
	var tasks []string
	for _, process := range processes {
		_, rest, found := strings.Cut(process, agentSupervisor)
		if fields := strings.Fields(rest); found && len(fields) > 0 {
			tasks = append(tasks, fields[0])
		}
	}
	return tasks
}

func refusal(workspace string, processes []string) error {
	if tasks := agentTasks(processes); len(tasks) > 0 {
		return fmt.Errorf(
			"an agent is working in %s (task %s); let it finish, or pass --stop-running to move anyway: "+
				"the task is interrupted and `devsy agent resume %s` runs it again on the new machine",
			workspace,
			strings.Join(tasks, ", "),
			workspace,
		)
	}
	running := userProcesses(processes)
	if len(running) == 0 {
		return nil
	}
	return fmt.Errorf(
		"programs are running in the workspace and would be stopped, not moved:\n  %s\n"+
			"let them finish first; to move anyway pass --stop-running",
		strings.Join(running, "\n  "),
	)
}
