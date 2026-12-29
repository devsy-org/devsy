package goal

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"time"
)

type devsyTask struct {
	Workspace   string `json:"workspace"`
	Name        string `json:"name"`
	Status      string `json:"status"`
	ExitCode    int    `json:"exitCode"`
	Question    string `json:"question"`
	LastOutput  string `json:"lastOutput"`
	Unreachable string `json:"unreachable"`
}

type observation struct {
	task devsyTask
	logs result
}

func (task devsyTask) matchesExit(exit int) bool {
	switch task.Status {
	case "done":
		return exit == 0
	case "waiting", "failed", "no_login", "stopped", "interrupted":
		return exit == 1
	default:
		return false
	}
}

func (s session) observedTask(data []byte, name string, waited result) (devsyTask, error) {
	var task devsyTask
	if json.Unmarshal(data, &task) != nil || task.Workspace != s.workspace || task.Name != name ||
		task.Unreachable != "" || !task.matchesExit(waited.Exit) {
		detail := waited.lastLine()
		if detail == "" {
			detail = "use a CLI with JSON wait support"
		}
		return devsyTask{}, fmt.Errorf(
			"agent wait returned no matching final task for %s in %s (exit %d): %s",
			name, s.workspace, waited.Exit, detail,
		)
	}
	return task, nil
}

func (s session) follow(ctx context.Context, name, logPath string) (observation, error) {
	var stdout bytes.Buffer
	waited, err := runShell(ctx, command{
		dir:     s.dir,
		timeout: s.l.agentTime() + time.Minute,
		run: s.l.devsyCommand(
			agentCommand,
			"wait",
			s.workspace,
			name,
			"--result-format",
			"json",
		),
		logPath: filepath.Join(s.logDir, s.prefix+"wait.log"),
		stdout:  &stdout,
	})
	if err != nil {
		return observation{}, err
	}
	task, err := s.observedTask(stdout.Bytes(), name, waited)
	if err != nil {
		return observation{}, err
	}
	logs, err := s.step(ctx, "logs", commandTimeout, agentCommand, "logs", s.workspace, name)
	if err != nil {
		return observation{}, err
	}
	if logs.Exit != 0 {
		return observation{}, fmt.Errorf(
			"could not read logs for %s in %s: %s",
			name,
			s.workspace,
			logs.lastLine(),
		)
	}
	logs.Exit = waited.Exit
	return observation{task: task, logs: logs}, writeEvidence(logPath, []byte(logs.Output))
}
