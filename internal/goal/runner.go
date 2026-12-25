package goal

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	toolsDir          = ".git/goal-tools"
	hostPlanFile      = "goal-plan.json"
	workspaceIDLength = 36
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

func quote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

func (l *loop) runAgent(ctx context.Context, number int, dir string, env []string, logPath string) (agentResult, error) {
	if l.agentsOnHost() {
		env = append(env, "DEVSY_TASK="+l.writerPrompt(env))
		res, err := runShell(ctx, dir, env, l.task.Agent, logPath, agentTimeout)
		if err != nil {
			return agentResult{}, err
		}
		return agentResult{Exit: res.Exit, Said: res.lastLine(), Asked: res.Exit == agentAskExit}, nil
	}
	return l.runInWorkspace(ctx, number, dir, env, logPath)
}

func (l *loop) agentsOnHost() bool {
	return l.task.Workspace == nil || l.task.Workspace.AgentsOnHost
}

func (l *loop) planOnHost(ctx context.Context, env []string, logPath string) (result, error) {
	if l.task.Workspace == nil {
		return runShell(ctx, l.neutralDir(), env, l.task.Planner, logPath, agentTimeout)
	}
	before, err := git(ctx, l.baseDir, "status", "--porcelain")
	if err != nil {
		return result{}, err
	}
	planPath := filepath.Join(l.baseDir, hostPlanFile)
	env = append(env, "DEVSY_PLAN_FILE="+hostPlanFile, "DEVSY_TASK="+l.plannerPrompt(hostPlanFile))
	res, err := runShell(ctx, l.baseDir, env, l.task.Planner, logPath, agentTimeout)
	if err != nil {
		return result{}, err
	}
	raw, readErr := os.ReadFile(planPath)
	_ = os.Remove(planPath)
	after, err := git(ctx, l.baseDir, "status", "--porcelain")
	if err != nil {
		return result{}, err
	}
	if after != before {
		return result{Exit: 1, Output: "the planner changed project files, which it may not do: " + after}, nil
	}
	if readErr != nil {
		return result{Exit: 1, Output: "the planner wrote no plan: " + res.lastLine()}, nil
	}
	return result{Output: string(raw)}, nil
}

func (l *loop) prepareTools(dir string, env []string) error {
	tools := filepath.Join(dir, filepath.FromSlash(toolsDir))
	if err := os.MkdirAll(tools, 0o755); err != nil {
		return err
	}
	if err := os.Chmod(tools, 0o777); err != nil {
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
	devsy := l.devsyBinary()
	if err := l.prepareTools(dir, env); err != nil {
		return agentResult{}, err
	}
	workspace := l.workspaceName(fmt.Sprintf("a%d", number))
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
	if spec.Provider != "" {
		up = append(up, "--provider", spec.Provider)
	}
	res, err := step("up", agentTimeout, up...)
	if err != nil {
		return agentResult{}, err
	}
	if res.Exit != 0 {
		return agentResult{}, fmt.Errorf("the agent's workspace did not start: %s", res.lastLine())
	}
	res, err = step("start", commandTimeout, l.agentStart(workspace, name, l.task.Agent, l.writerName(), l.writerPrompt(env))...)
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
		case "no_login":
			return agentResult{
				Exit: agentAskExit, Asked: true,
				Said: "The agent " + l.writerName() + " is not signed in inside the workspace. Sign it in, or pass its key with --pass-env, then run again?",
			}, nil
		}
		exit := task.ExitCode
		if exit == 0 {
			exit = 1
		}
		return agentResult{Exit: exit, Said: task.Status + ": " + task.LastOutput}, nil
	}
	return agentResult{Exit: 1, Said: "the agent task is missing from the workspace"}, nil
}

func (l *loop) workspaceName(suffix string) string {
	id := strings.NewReplacer(".", "-", "_", "-").Replace(l.task.ID)
	if len(id) > workspaceIDLength {
		sum := sha256.Sum256([]byte(l.task.ID))
		id = strings.Trim(id[:workspaceIDLength-7], "-") + "-" + hex.EncodeToString(sum[:3])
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

func (l *loop) agentStart(workspace, name, command, agent, prompt string) []string {
	args := []string{"agent", "start", workspace, "--name", name, "--task", prompt, "--timeout", agentTimeout.String()}
	if command == "" {
		args = append(args, "--agent", agent)
	} else {
		args = append(args, "--agent", agent+"=. "+toolsDir+"/task.env; "+command, "--waiting-exit", fmt.Sprint(agentAskExit))
	}
	for _, variable := range l.task.PassEnv {
		args = append(args, "--pass-env", variable)
	}
	return args
}

func (l *loop) writerPrompt(env []string) string {
	lines := []string{
		l.task.Goal,
		"",
		"Change only what this goal needs. Other pages and behaviour must stay exactly as they are.",
		"Do not edit these files, they are used to judge the change: " + strings.Join(l.contract.Protected, ", ") + ".",
	}
	if len(l.task.Paths) > 0 {
		lines = append(lines, "Stay inside: "+strings.Join(l.task.Paths, ", ")+".")
	}
	for _, entry := range env {
		name, value, _ := strings.Cut(entry, "=")
		switch {
		case value == "":
		case name == "DEVSY_FEEDBACK":
			lines = append(lines, "", "An earlier attempt was rejected by independent checks. Start from the original files and avoid this:", value)
		case name == "DEVSY_ANSWER":
			lines = append(lines, "", "Answer to your earlier question: "+value)
		}
	}
	return strings.Join(lines, "\n")
}

func (l *loop) plannerPrompt(planFile string) string {
	return strings.Join([]string{
		"Another agent will change this project to reach the goal below. You write the checks that decide whether it did. Do not change any project file.",
		"",
		"Goal: " + l.task.Goal,
		"",
		"The site is built with `" + l.contract.Build + "` into `" + l.contract.Output + "` and served from the root of a web address.",
		"Write the file " + planFile + " with this JSON shape:",
		`{"checks": [{"name": "short-name", "run": "shell command"}], "pages": ["/page.html"], "notes": "one sentence"}`,
		"Each check runs later on another machine with DEVSY_URL set to the address of the running site, for example",
		`curl -fsS "$DEVSY_URL/page.html" | grep -q 'text'. Only sh, curl and grep are available there.`,
		"A check must exit 0 only when the goal is met, and it must fail on the site as it is now.",
		"pages lists the address paths that should look different once the goal is met; every other page must stay the same.",
		`If the goal cannot be checked this way, write {"checks": [], "pages": [], "notes": "why"}.`,
	}, "\n")
}

func (l *loop) planInWorkspace(ctx context.Context, logPath string) (result, error) {
	logDir := filepath.Dir(logPath)
	before, err := git(ctx, l.baseDir, "status", "--porcelain")
	if err != nil {
		return result{}, err
	}
	env := []string{"DEVSY_GOAL=" + l.task.Goal, "DEVSY_PLAN_FILE=" + toolsDir + "/plan.json"}
	if err := l.prepareTools(l.baseDir, env); err != nil {
		return result{}, err
	}
	if res, err := l.projectShell(ctx, l.baseDir, "true", filepath.Join(logDir, "planner-workspace.log"), commandTimeout); err != nil || res.Exit != 0 {
		return res, err
	}
	workspace := l.workspaces[l.baseDir]
	run := func(label string, timeout time.Duration, args ...string) (result, error) {
		return runShell(ctx, l.baseDir, nil, l.devsyCommand(args...), filepath.Join(logDir, "planner-"+label+".log"), timeout)
	}
	start := l.agentStart(workspace, "plan", l.task.Planner, l.task.PlannerName, l.plannerPrompt(toolsDir+"/plan.json"))
	if res, err := run("start", commandTimeout, start...); err != nil || res.Exit != 0 {
		return res, err
	}
	if _, err := run("wait", agentTimeout+time.Minute, "agent", "wait", workspace, "plan"); err != nil {
		return result{}, err
	}
	logs, err := run("logs", commandTimeout, "agent", "logs", workspace, "plan")
	if err != nil {
		return result{}, err
	}
	if err := os.WriteFile(logPath, []byte(logs.Output), 0o644); err != nil {
		return result{}, err
	}
	after, err := git(ctx, l.baseDir, "status", "--porcelain")
	if err != nil {
		return result{}, err
	}
	if after != before {
		return result{Exit: 1, Output: "the planner changed project files, which it may not do: " + after}, nil
	}
	raw, err := os.ReadFile(filepath.Join(l.baseDir, filepath.FromSlash(toolsDir), "plan.json"))
	if err != nil {
		return result{Exit: 1, Output: "the planner wrote no plan: " + logs.lastLine()}, nil
	}
	return result{Output: string(raw)}, nil
}

func (l *loop) devsyCommand(args ...string) string {
	devsy := l.devsyBinary()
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
		workspace = l.workspaceName(fmt.Sprintf("c%d", len(l.workspaces)))
		up := []string{"workspace", "up", dir, "--id", workspace, "--ide", "none", "--no-status"}
		if l.task.Workspace.FallbackImage != "" {
			up = append(up, "--fallback-image", l.task.Workspace.FallbackImage)
		}
		if l.task.Workspace.Provider != "" {
			up = append(up, "--provider", l.task.Workspace.Provider)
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
			return res, fmt.Errorf("the workspace for the checks did not start: %s", res.lastLine())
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
