package goal

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/devsy-org/devsy/internal/flags/names"
)

const (
	toolsDir          = ".git/goal-tools"
	workspacePlanFile = toolsDir + "/plan.json"
	hostPlanFile      = "goal-plan.json"
	workspaceIDLength = 36
	hashSuffixLength  = 7
	planTaskName      = "plan"
	agentCommand      = "agent"
	workspaceCommand  = "workspace"
	forceFlag         = "--force"
)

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

type agentRun struct {
	number  int
	dir     string
	env     []string
	logPath string
}

func quote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

func (l *loop) runAgent(ctx context.Context, run agentRun) (agentResult, error) {
	if err := l.withinLimits(); err != nil {
		return agentResult{}, err
	}
	if !l.agentsOnHost() {
		return l.runInWorkspace(ctx, run)
	}
	env := slices.Concat(run.env, []string{"DEVSY_TASK=" + l.writerPrompt(run.env)})
	res, err := runShell(ctx, command{
		dir: filepath.Join(run.dir, l.task.subpath), env: env, run: l.task.Agent,
		logPath: run.logPath, timeout: l.agentTime(),
	})
	if err != nil {
		return agentResult{}, err
	}
	return agentResult{Exit: res.Exit, Said: res.lastLine(), Asked: res.Exit == agentAskExit}, nil
}

func (l *loop) agentsOnHost() bool {
	return l.task.Workspace == nil || l.task.Workspace.AgentsOnHost
}

func (l *loop) projectState(ctx context.Context) (string, error) {
	if err := l.stageCheckout(ctx, l.baseDir, l.record.BaseCommit, "-A"); err != nil {
		return "", err
	}
	return l.captureGit(ctx, l.baseDir, "write-tree")
}

func (l *loop) untouched(ctx context.Context, before string) (string, error) {
	after, err := l.projectState(ctx)
	if err != nil {
		return "", err
	}
	if after != before {
		return "the planner changed project files, which it may not do", nil
	}
	return "", nil
}

func (l *loop) planBesideProject(
	ctx context.Context,
	env []string,
	logPath, before string,
) (result, error) {
	res, err := runShell(ctx, command{
		dir:     l.neutralDir(),
		env:     env,
		run:     l.task.Planner,
		logPath: logPath,
		timeout: l.agentTime(),
	})
	if err != nil {
		return result{}, err
	}
	if problem, err := l.untouched(ctx, before); err != nil || problem != "" {
		return result{Exit: 1, Output: problem}, err
	}
	return res, nil
}

func (l *loop) planOnHost(ctx context.Context, env []string, logPath string) (result, error) {
	before, err := l.projectState(ctx)
	if err != nil {
		return result{}, err
	}
	if l.task.Workspace == nil {
		return l.planBesideProject(ctx, env, logPath, before)
	}
	planPath := filepath.Join(l.baseDir, hostPlanFile)
	env = append(env, "DEVSY_PLAN_FILE="+hostPlanFile, "DEVSY_TASK="+l.plannerPrompt(hostPlanFile))
	res, err := runShell(ctx, command{
		dir: l.baseDir, env: env, run: l.task.Planner, logPath: logPath, timeout: l.agentTime(),
	})
	if err != nil {
		return result{}, err
	}
	raw, readErr := os.ReadFile(planPath) //nolint:gosec // the plan file this run asked for
	_ = os.Remove(planPath)
	problem, err := l.untouched(ctx, before)
	if err != nil {
		return result{}, err
	}
	if problem == "" && readErr != nil {
		problem = "the planner wrote no plan: " + res.lastLine()
	}
	if problem != "" {
		return result{Exit: 1, Output: problem}, nil
	}
	return result{Exit: res.Exit, Output: string(raw)}, nil
}

func (l *loop) prepareTools(dir string, env []string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	tools := filepath.FromSlash(toolsDir)
	if err := root.MkdirAll(tools, 0o750); err != nil {
		return err
	}
	//nolint:gosec // the workspace's own user must be able to write the plan here
	if err := root.Chmod(tools, 0o777); err != nil {
		return err
	}
	var lines []string
	for _, entry := range env {
		name, value, _ := strings.Cut(entry, "=")
		lines = append(lines, "export "+name+"="+quote(value))
	}
	if err := root.WriteFile(
		filepath.Join(tools, "task.env"),
		[]byte(strings.Join(lines, "\n")+"\n"),
		0o644,
	); err != nil {
		return err
	}
	for _, tool := range l.task.Workspace.Tools {
		raw, err := os.ReadFile(tool) //nolint:gosec // a tool file the task names
		if err != nil {
			return err
		}
		//nolint:gosec // the workspace's own user must be able to run it
		if err := root.WriteFile(
			filepath.Join(tools, filepath.Base(tool)),
			raw,
			0o755,
		); err != nil {
			return err
		}
	}
	return nil
}

type session struct {
	l         *loop
	dir       string
	logDir    string
	prefix    string
	workspace string
}

func (s session) step(
	ctx context.Context,
	label string,
	timeout time.Duration,
	args ...string,
) (result, error) {
	return runShell(ctx, command{
		dir: s.dir, run: s.l.devsyCommand(args...),
		logPath: filepath.Join(s.logDir, s.prefix+label+".log"), timeout: timeout,
	})
}

func (l *loop) upArgs(dir, workspace string) []string {
	up := []string{workspaceCommand, "up", dir, "--id", workspace, "--ide", "none", "--no-status"}
	if l.task.Workspace.FallbackImage != "" {
		up = append(up, "--fallback-image", l.task.Workspace.FallbackImage)
	}
	if l.origin != "" {
		up = append(up, names.Flag(names.RestrictHostAccess))
	}
	return up
}

func (l *loop) runInWorkspace(ctx context.Context, run agentRun) (agentResult, error) {
	if err := l.prepareTools(run.dir, run.env); err != nil {
		return agentResult{}, err
	}
	s := session{
		l: l, dir: run.dir, logDir: filepath.Dir(run.logPath), prefix: "workspace-",
		workspace: l.workspaceName(fmt.Sprintf("a%d", run.number)),
	}
	name := attemptFolder(run.number)
	defer func() {
		_, _ = s.step(context.WithoutCancel(ctx), "delete", commandTimeout,
			workspaceCommand, "delete", s.workspace, forceFlag)
	}()
	res, err := s.step(ctx, "up", agentTimeout, l.upArgs(run.dir, s.workspace)...)
	if err != nil {
		return agentResult{}, err
	}
	if res.Exit != 0 {
		return agentResult{}, fmt.Errorf("the agent's workspace did not start: %s", res.lastLine())
	}
	if err := s.limit(ctx); err != nil {
		return agentResult{}, err
	}
	start := l.agentStart(s.workspace, agentSpec{
		name: name, command: l.task.Agent, agent: l.writerName(), prompt: l.writerPrompt(run.env),
	})
	res, err = s.step(ctx, "start", commandTimeout, start...)
	if err != nil {
		return agentResult{}, err
	}
	if res.Exit != 0 {
		return agentResult{Exit: res.Exit, Said: "the agent did not start: " + res.lastLine()}, nil
	}
	if _, err := s.follow(ctx, name, run.logPath); err != nil {
		return agentResult{}, err
	}
	status, err := s.step(ctx, "status", commandTimeout,
		agentCommand, "status", s.workspace, "--result-format", "json")
	if err != nil {
		return agentResult{}, err
	}
	return l.readStatus(status, name), nil
}

func (s session) follow(ctx context.Context, name, logPath string) (result, error) {
	waited, err := s.step(
		ctx,
		"wait",
		s.l.agentTime()+time.Minute,
		agentCommand,
		"wait",
		s.workspace,
		name,
		"--result-format", "text",
	)
	if err != nil {
		return result{}, err
	}
	logs, err := s.step(ctx, "logs", commandTimeout, agentCommand, "logs", s.workspace, name)
	if err != nil {
		return result{}, err
	}
	if waited.Exit != 0 {
		logs.Exit = waited.Exit
	}
	return logs, writeEvidence(logPath, []byte(logs.Output))
}

func (l *loop) readStatus(status result, name string) agentResult {
	var tasks []devsyTask
	start := strings.Index(status.Output, "[")
	if start < 0 || json.Unmarshal([]byte(status.Output[start:]), &tasks) != nil {
		return agentResult{
			Exit: 1,
			Said: "the agent's state could not be read: " + status.lastLine(),
		}
	}
	for _, task := range tasks {
		if task.Name == name {
			return l.taskResult(task)
		}
	}
	return agentResult{Exit: 1, Said: "the agent task is missing from the workspace"}
}

func (l *loop) taskResult(task devsyTask) agentResult {
	switch task.Status {
	case "done":
		return agentResult{Said: task.LastOutput}
	case "waiting":
		return agentResult{Exit: agentAskExit, Said: task.LastOutput, Asked: true}
	case "no_login":
		return agentResult{
			Exit: agentAskExit, Asked: true,
			Said: "The agent " + l.writerName() + " is not signed in inside the workspace. " +
				"Sign it in, or pass its key with --pass-env, then run again?",
		}
	}
	exit := task.ExitCode
	if exit == 0 {
		exit = 1
	}
	return agentResult{Exit: exit, Said: task.Status + ": " + task.LastOutput}
}

func (l *loop) workspaceName(suffix string) string {
	id := strings.NewReplacer(".", "-", "_", "-").Replace(l.task.ID)
	if id != l.task.ID || len(id) > workspaceIDLength {
		sum := sha256.Sum256([]byte(l.task.ID))
		kept := min(len(id), workspaceIDLength-hashSuffixLength)
		id = strings.Trim(id[:kept], "-") + "-" + hex.EncodeToString(sum[:3])
	}
	return "goal-" + id + "-" + suffix
}

func (l *loop) devsyBinary() string {
	if l.task.Workspace.Devsy != "" {
		return l.task.Workspace.Devsy
	}
	if self, err := os.Executable(); err == nil {
		return self
	}
	return "devsy"
}

type agentSpec struct {
	name    string
	command string
	agent   string
	prompt  string
}

func (l *loop) agentStart(workspace string, spec agentSpec) []string {
	args := []string{
		agentCommand, "start", workspace, "--name", spec.name, "--task", spec.prompt,
		"--timeout", l.agentTime().String(),
	}
	if spec.command == "" {
		args = append(args, "--agent", spec.agent)
	} else {
		command := ". " + toolsDir + "/task.env; "
		if l.task.subpath != "" && spec.name != planTaskName {
			command += "cd " + quote(l.task.subpath) + " || exit; "
		}
		args = append(args,
			"--agent", spec.agent+"="+command+spec.command,
			"--waiting-exit", fmt.Sprint(agentAskExit))
	}
	for _, variable := range l.task.PassEnv {
		args = append(args, "--pass-env", variable)
	}
	return args
}

func (l *loop) planInWorkspace(ctx context.Context, logPath string) (result, error) {
	logDir := filepath.Dir(logPath)
	before, err := l.projectState(ctx)
	if err != nil {
		return result{}, err
	}
	env := []string{"DEVSY_GOAL=" + l.task.Goal, "DEVSY_PLAN_FILE=" + workspacePlanFile}
	if err := l.prepareTools(l.baseDir, env); err != nil {
		return result{}, err
	}
	s := session{l: l, dir: l.baseDir, logDir: logDir, prefix: "planner-"}
	if l.task.Workspace.limited() {
		s.workspace = l.workspaceName("p")
		defer func() {
			_, _ = s.step(context.WithoutCancel(ctx), "delete", commandTimeout,
				workspaceCommand, "delete", s.workspace, forceFlag)
		}()
		if err := s.startLimited(ctx); err != nil {
			return result{}, err
		}
	} else {
		res, err := l.projectShell(ctx, command{
			dir:     l.baseDir,
			run:     "true",
			logPath: filepath.Join(logDir, "planner-workspace.log"),
			timeout: commandTimeout,
		})
		if err != nil || res.Exit != 0 {
			return res, err
		}
		s.workspace = l.workspaces[l.baseDir]
	}
	start := l.agentStart(s.workspace, agentSpec{
		name: planTaskName, command: l.task.Planner, agent: l.task.PlannerName,
		prompt: l.plannerPrompt(workspacePlanFile),
	})
	if res, err := s.step(ctx, "start", commandTimeout, start...); err != nil || res.Exit != 0 {
		return res, err
	}
	logs, err := s.follow(ctx, planTaskName, logPath)
	if err != nil {
		return result{}, err
	}
	return l.workspacePlan(ctx, before, logs)
}

func (l *loop) workspacePlan(ctx context.Context, before string, logs result) (result, error) {
	problem, err := l.untouched(ctx, before)
	if err != nil {
		return result{}, err
	}
	if problem != "" {
		return result{Exit: 1, Output: problem}, nil
	}
	root, err := os.OpenRoot(l.baseDir)
	if err != nil {
		return result{}, err
	}
	defer func() { _ = root.Close() }()
	raw, readErr := root.ReadFile(filepath.FromSlash(workspacePlanFile))
	if errors.Is(readErr, os.ErrNotExist) {
		return result{Exit: 1, Output: "the planner wrote no plan: " + logs.lastLine()}, nil
	}
	return result{Exit: logs.Exit, Output: string(raw)}, readErr
}

func (l *loop) devsyCommand(args ...string) string {
	quoted := []string{"DEVSY_CONTEXT=", "DEVSY_PROVIDER=", quote(l.devsyBinary())}
	if l.task.Workspace.Context != "" {
		quoted = append(quoted, "--context", quote(l.task.Workspace.Context))
	}
	if l.task.Workspace.Provider != "" {
		quoted = append(quoted, "--provider", quote(l.task.Workspace.Provider))
	}
	for _, arg := range args {
		quoted = append(quoted, quote(arg))
	}
	return strings.Join(quoted, " ")
}

func (l *loop) deleteWorkspace(ctx context.Context, dir, workspace string) {
	_, _ = runShell(ctx, command{
		dir:     dir,
		run:     l.devsyCommand(workspaceCommand, "delete", workspace, forceFlag),
		timeout: commandTimeout,
	})
	delete(l.workspaces, dir)
}

func (l *loop) checkWorkspace(ctx context.Context, c command) (string, error) {
	if workspace, ok := l.workspaces[c.dir]; ok {
		return workspace, nil
	}
	workspace := l.workspaceName(fmt.Sprintf("c%d", len(l.workspaces)))
	l.workspaces[c.dir] = workspace
	res, err := runShell(ctx, command{
		dir: c.dir,
		run: l.devsyCommand(l.upArgs(c.dir, workspace)...),
		logPath: filepath.Join(
			filepath.Dir(c.logPath),
			"workspace-check-up.log",
		),
		timeout: l.agentTime(),
	})
	if err != nil {
		return "", err
	}
	if res.Exit != 0 {
		l.deleteWorkspace(ctx, c.dir, workspace)
		return "", fmt.Errorf("the workspace for the checks did not start: %s", res.lastLine())
	}
	return workspace, nil
}

func (l *loop) projectShell(ctx context.Context, c command) (result, error) {
	if l.task.Workspace == nil {
		return runShell(ctx, c)
	}
	workspace, err := l.checkWorkspace(ctx, c)
	if err != nil {
		return result{}, err
	}
	c.run = l.devsyCommand(
		workspaceCommand,
		"exec",
		workspace,
		"--no-status",
		"--",
		"sh",
		"-c",
		c.run,
	)
	return runShell(ctx, c)
}

func (l *loop) deleteWorkspaces(ctx context.Context) {
	for dir, workspace := range l.workspaces {
		l.deleteWorkspace(ctx, dir, workspace)
	}
}
