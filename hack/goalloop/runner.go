package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const toolsDir = ".git/goal-tools"

type agentResult struct {
	Exit  int
	Said  string
	Asked bool
}

type devsyTask struct {
	Name       string `json:"name"`
	Status     string `json:"status"`
	ExitCode   int    `json:"exitCode"`
	LastOutput string `json:"lastOutput"`
}

func quote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

func (l *loop) runAgent(ctx context.Context, number int, dir string, env []string, logPath string) (agentResult, error) {
	if l.task.Workspace == nil {
		res, err := runShell(ctx, dir, env, l.task.Agent, logPath, agentTimeout)
		if err != nil {
			return agentResult{}, err
		}
		return agentResult{Exit: res.Exit, Said: res.lastLine(), Asked: res.Exit == agentAskExit}, nil
	}
	return l.runInWorkspace(ctx, number, dir, env, logPath)
}

func (l *loop) prepareTools(dir string, env []string) error {
	tools := filepath.Join(dir, filepath.FromSlash(toolsDir))
	if err := os.MkdirAll(tools, 0o755); err != nil {
		return err
	}
	var lines []string
	for _, entry := range env {
		name, value, _ := strings.Cut(entry, "=")
		lines = append(lines, "export "+name+"="+quote(value))
	}
	if err := os.WriteFile(filepath.Join(tools, "task.env"), []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		return err
	}
	for _, tool := range l.task.Workspace.Tools {
		raw, err := os.ReadFile(tool)
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(tools, filepath.Base(tool)), raw, 0o755); err != nil {
			return err
		}
	}
	return nil
}

func (l *loop) runInWorkspace(
	ctx context.Context,
	number int,
	dir string,
	env []string,
	logPath string,
) (agentResult, error) {
	spec := l.task.Workspace
	devsy := spec.Devsy
	if devsy == "" {
		devsy = "devsy"
	}
	if err := l.prepareTools(dir, env); err != nil {
		return agentResult{}, err
	}
	workspace := fmt.Sprintf("goal-%s-%d", strings.NewReplacer(".", "-", "_", "-").Replace(l.task.ID), number)
	name := fmt.Sprintf("attempt-%d", number)
	logDir := filepath.Dir(logPath)
	step := func(label string, timeout time.Duration, args ...string) (result, error) {
		quoted := []string{quote(devsy)}
		for _, arg := range args {
			quoted = append(quoted, quote(arg))
		}
		return runShell(ctx, dir, nil, strings.Join(quoted, " "), filepath.Join(logDir, "workspace-"+label+".log"), timeout)
	}
	defer func() {
		cleanup := context.WithoutCancel(ctx)
		quoted := quote(devsy) + " workspace delete " + quote(workspace) + " --force"
		_, _ = runShell(cleanup, dir, nil, quoted, filepath.Join(logDir, "workspace-delete.log"), commandTimeout)
	}()

	up := []string{"workspace", "up", dir, "--id", workspace, "--ide", "none", "--no-status"}
	if spec.FallbackImage != "" {
		up = append(up, "--fallback-image", spec.FallbackImage)
	}
	res, err := step("up", agentTimeout, up...)
	if err != nil {
		return agentResult{}, err
	}
	if res.Exit != 0 {
		return agentResult{Exit: res.Exit, Said: "the workspace did not start: " + res.lastLine()}, nil
	}
	command := ". " + toolsDir + "/task.env; " + l.task.Agent
	res, err = step("start", commandTimeout,
		"agent", "start", workspace, "--name", name, "--task", l.task.Goal,
		"--agent", l.writerName()+"="+command,
		"--waiting-exit", fmt.Sprint(agentAskExit), "--timeout", agentTimeout.String())
	if err != nil {
		return agentResult{}, err
	}
	if res.Exit != 0 {
		return agentResult{Exit: res.Exit, Said: "the agent did not start: " + res.lastLine()}, nil
	}
	if _, err := step("wait", agentTimeout+time.Minute, "agent", "wait", workspace, name); err != nil {
		return agentResult{}, err
	}
	logs, err := step("logs", commandTimeout, "agent", "logs", workspace, name)
	if err != nil {
		return agentResult{}, err
	}
	if err := os.WriteFile(logPath, []byte(logs.Output), 0o644); err != nil {
		return agentResult{}, err
	}
	status, err := step("status", commandTimeout, "agent", "status", workspace, "--result-format", "json")
	if err != nil {
		return agentResult{}, err
	}
	var tasks []devsyTask
	start := strings.Index(status.Output, "[")
	if start < 0 || json.Unmarshal([]byte(status.Output[start:]), &tasks) != nil {
		return agentResult{Exit: 1, Said: "the agent's state could not be read: " + status.lastLine()}, nil
	}
	for _, task := range tasks {
		if task.Name != name {
			continue
		}
		switch task.Status {
		case "done":
			return agentResult{Said: task.LastOutput}, nil
		case "waiting":
			return agentResult{Exit: agentAskExit, Said: task.LastOutput, Asked: true}, nil
		}
		exit := task.ExitCode
		if exit == 0 {
			exit = 1
		}
		return agentResult{Exit: exit, Said: task.Status + ": " + task.LastOutput}, nil
	}
	return agentResult{Exit: 1, Said: "the agent task is missing from the workspace"}, nil
}

func (l *loop) devsyCommand(args ...string) string {
	devsy := l.task.Workspace.Devsy
	if devsy == "" {
		devsy = "devsy"
	}
	quoted := []string{quote(devsy)}
	for _, arg := range args {
		quoted = append(quoted, quote(arg))
	}
	return strings.Join(quoted, " ")
}

func (l *loop) projectShell(
	ctx context.Context,
	dir, command, logPath string,
	timeout time.Duration,
) (result, error) {
	if l.task.Workspace == nil {
		return runShell(ctx, dir, nil, command, logPath, timeout)
	}
	workspace, ok := l.workspaces[dir]
	if !ok {
		workspace = fmt.Sprintf("goal-%s-check-%d",
			strings.NewReplacer(".", "-", "_", "-").Replace(l.task.ID), len(l.workspaces))
		up := []string{"workspace", "up", dir, "--id", workspace, "--ide", "none", "--no-status"}
		if l.task.Workspace.FallbackImage != "" {
			up = append(up, "--fallback-image", l.task.Workspace.FallbackImage)
		}
		upLog := filepath.Join(filepath.Dir(logPath), "workspace-check-up.log")
		l.workspaces[dir] = workspace
		res, err := runShell(ctx, dir, nil, l.devsyCommand(up...), upLog, agentTimeout)
		if err != nil {
			return res, err
		}
		if res.Exit != 0 {
			delete(l.workspaces, dir)
			_, _ = runShell(ctx, dir, nil, l.devsyCommand("workspace", "delete", workspace, "--force"), "", commandTimeout)
			res.Output = "the workspace for the checks did not start: " + res.lastLine()
			return res, nil
		}
	}
	return runShell(ctx, dir, nil,
		l.devsyCommand("workspace", "exec", workspace, "--no-status", "--", "sh", "-c", command), logPath, timeout)
}

func (l *loop) deleteWorkspaces(ctx context.Context) {
	for dir, workspace := range l.workspaces {
		_, _ = runShell(ctx, dir, nil, l.devsyCommand("workspace", "delete", workspace, "--force"), "", commandTimeout)
		delete(l.workspaces, dir)
	}
}
