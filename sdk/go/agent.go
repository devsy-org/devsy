package devsy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"time"
)

type AgentTask struct {
	Workspace   string   `json:"workspace"`
	Name        string   `json:"name"`
	Agent       string   `json:"agent"`
	Status      string   `json:"status"`
	Task        string   `json:"task"`
	Question    string   `json:"question"`
	QuestionID  string   `json:"questionId"`
	Options     []string `json:"options"`
	LastOutput  string   `json:"lastOutput"`
	Error       string   `json:"error"`
	Files       int      `json:"files"`
	Added       int      `json:"added"`
	Removed     int      `json:"removed"`
	Kept        bool     `json:"kept"`
	KeptBranch  string   `json:"keptBranch"`
	KeptCommit  string   `json:"keptCommit"`
	DeliveredTo string   `json:"deliveredTo"`
	Unreachable string   `json:"unreachable"`
	Turn        *int     `json:"turn,omitempty"`
	ExitCode    *int     `json:"exitCode,omitempty"`
}

type AgentReviewState struct {
	Name     string `json:"name"`
	Status   string `json:"status"`
	Turn     *int   `json:"turn,omitempty"`
	ExitCode *int   `json:"exitCode,omitempty"`
}

type AgentReview struct {
	State AgentReviewState `json:"state"`
	ID    *string          `json:"id,omitempty"`
	Diff  string           `json:"diff"`
}

type AgentStartOptions struct {
	Workspace   string
	Task        string
	Agent       string
	Name        string
	PassEnv     []string
	Timeout     time.Duration
	Replace     bool
	WaitingExit int
	LoginExit   int
	Log         io.Writer
	Setup       *AgentSetupOptions
}

type AgentSetupOptions struct {
	RunID   string
	Timeout time.Duration
}

type AgentAnswerOptions struct {
	Name       string
	QuestionID string
	PassEnv    []string
}

type AgentKeepOptions struct {
	Name   string
	Branch string
	Source string
}

func (c *Client) AgentStart(ctx context.Context, opts AgentStartOptions) (*AgentTask, error) {
	if err := checkTask(opts.Workspace, opts.Name); err != nil {
		return nil, err
	}
	if opts.Task == "" || opts.Agent == "" {
		return nil, errors.New("a task and an agent are required")
	}
	setup, err := agentSetupFlags(opts.Setup)
	if err != nil {
		return nil, err
	}
	args := append([]string{cmdAgent, "start"}, opts.flags()...)
	args = append(args, setup...)
	return c.agentTask(ctx, invocation{
		args:   append(args, "--", opts.Workspace),
		stderr: opts.Log,
	})
}

func agentSetupFlags(setup *AgentSetupOptions) ([]string, error) {
	if setup == nil {
		return nil, nil
	}
	if err := validateSetupRun(setup.RunID, setup.Timeout); err != nil {
		return nil, err
	}
	args := []string{"--require-setup=" + setup.RunID}
	if setup.Timeout > 0 {
		wait := strconv.FormatInt(setup.Timeout.Milliseconds(), 10) + "ms"
		args = append(args, "--setup-timeout="+wait)
	}
	return args, nil
}

func (opts AgentStartOptions) flags() []string {
	args := []string{"--task=" + opts.Task, "--agent=" + opts.Agent}
	for _, name := range opts.PassEnv {
		args = append(args, "--pass-env="+name)
	}
	for _, option := range []struct{ flag, value string }{
		{"--name=", opts.Name},
		{"--waiting-exit=", positive(opts.WaitingExit)},
		{"--login-exit=", positive(opts.LoginExit)},
		{"--timeout=", duration(opts.Timeout)},
	} {
		if option.value != "" {
			args = append(args, option.flag+option.value)
		}
	}
	if opts.Replace {
		args = append(args, "--replace")
	}
	return args
}

func (c *Client) AgentStatus(ctx context.Context, workspace, name string) ([]AgentTask, error) {
	args := []string{cmdAgent, cmdStatus}
	if workspace != "" || name != "" {
		if err := checkTask(workspace, name); err != nil {
			return nil, err
		}
		args = append(args, target(workspace, name)...)
	}
	out, err := c.run(ctx, invocation{args: args})
	if err != nil {
		return nil, err
	}
	var tasks []AgentTask
	if err := json.Unmarshal(out, &tasks); err != nil {
		return nil, fmt.Errorf("devsy: read the agent tasks: %w", err)
	}
	return tasks, nil
}

func (c *Client) AgentWait(ctx context.Context, workspace, name string) (*AgentTask, error) {
	if err := checkNames(workspace, name); err != nil {
		return nil, err
	}
	out, err := c.run(ctx, invocation{args: []string{cmdAgent, "wait", "--", workspace, name}})
	var reported *Error
	if err != nil && (!errors.As(err, &reported) || reported.ExitCode != 1) {
		return nil, err
	}
	if task := readWaitTask(
		out,
		workspace,
		name,
	); task != nil &&
		waitStatusMatches(task.Status, err) {
		return task, nil
	}
	if err != nil {
		return nil, err
	}
	return nil, errors.New("devsy: no matching final task; use a CLI that supports JSON agent wait")
}

func readWaitTask(out []byte, workspace, name string) *AgentTask {
	var reply struct {
		AgentTask
		Options []*string `json:"options"`
	}
	if json.Unmarshal(out, &reply) != nil || reply.Workspace != workspace || reply.Name != name {
		return nil
	}
	if reply.Unreachable != "" || slices.Contains(reply.Options, nil) {
		return nil
	}
	for _, option := range reply.Options {
		reply.AgentTask.Options = append(reply.AgentTask.Options, *option)
	}
	return &reply.AgentTask
}

func waitStatusMatches(status string, err error) bool {
	switch status {
	case "done":
		return err == nil
	case "waiting", "failed", "no_login", "stopped", "interrupted":
		return err != nil
	default:
		return false
	}
}

func (c *Client) AgentAnswer(
	ctx context.Context, workspace, answer string, opts AgentAnswerOptions,
) (*AgentTask, error) {
	if err := checkTask(workspace, opts.Name); err != nil {
		return nil, err
	}
	if answer == "" {
		return nil, errors.New("an answer is required")
	}
	args := []string{cmdAgent, "answer"}
	for _, name := range opts.PassEnv {
		args = append(args, "--pass-env="+name)
	}
	if opts.QuestionID != "" {
		args = append(args, "--question-id="+opts.QuestionID)
	}
	if opts.Name != "" {
		args = append(args, "--name="+opts.Name)
	}
	return c.agentTask(ctx, invocation{args: append(args, "--", workspace, answer)})
}

func (c *Client) AgentDiff(ctx context.Context, workspace, name string) (string, error) {
	if err := checkTask(workspace, name); err != nil {
		return "", err
	}
	out, err := c.run(
		ctx,
		invocation{args: append([]string{cmdAgent, "diff"}, target(workspace, name)...)},
	)
	return string(out), err
}

func (c *Client) AgentReview(
	ctx context.Context, workspace, name string,
) (*AgentReview, error) {
	if err := checkNames(workspace, name); err != nil {
		return nil, err
	}
	out, err := c.run(ctx, invocation{args: []string{cmdAgent, "review", "--", workspace, name}})
	if err != nil {
		return nil, err
	}
	return readAgentReview(out, name)
}

func readAgentReview(out []byte, name string) (*AgentReview, error) {
	var reply struct {
		State AgentReviewState `json:"state"`
		ID    *string          `json:"id"`
		Diff  *string          `json:"diff"`
	}
	if err := json.Unmarshal(out, &reply); err != nil {
		return nil, fmt.Errorf("devsy: read the agent review: %w", err)
	}
	if reply.State.Name != name || reply.State.Status == "" || reply.Diff == nil ||
		(reply.ID != nil && *reply.ID == "") {
		return nil, errors.New("devsy: invalid review for the requested agent task")
	}
	return &AgentReview{State: reply.State, ID: reply.ID, Diff: *reply.Diff}, nil
}

func (c *Client) AgentKeep(
	ctx context.Context, workspace string, opts AgentKeepOptions,
) (*AgentTask, error) {
	if err := checkTask(workspace, opts.Name); err != nil {
		return nil, err
	}
	return c.keepAgent(ctx, workspace, opts, []string{cmdAgent, cmdKeep})
}

func (c *Client) AgentKeepReviewed(
	ctx context.Context, workspace, reviewID string, opts AgentKeepOptions,
) (*AgentTask, error) {
	if err := checkNames(workspace, opts.Name); err != nil {
		return nil, err
	}
	if reviewID == "" {
		return nil, errors.New("a review ID is required")
	}
	return c.keepAgent(ctx, workspace, opts, []string{cmdAgent, cmdKeep, "--review-id=" + reviewID})
}

func (c *Client) keepAgent(
	ctx context.Context, workspace string, opts AgentKeepOptions, args []string,
) (*AgentTask, error) {
	if opts.Branch != "" {
		args = append(args, "--branch="+opts.Branch)
	}
	if opts.Source != "" {
		args = append(args, "--source="+opts.Source)
	}
	return c.agentTask(ctx, invocation{args: append(args, target(workspace, opts.Name)...)})
}

func (c *Client) agentTask(ctx context.Context, inv invocation) (*AgentTask, error) {
	out, err := c.run(ctx, inv)
	if err != nil {
		return nil, err
	}
	var task AgentTask
	if err := json.Unmarshal(out, &task); err != nil || task.Name == "" {
		return nil, fmt.Errorf("devsy: read the agent task: unexpected output %q", out)
	}
	return &task, nil
}

func checkTask(workspace, name string) error {
	if name == "" {
		return checkName(workspace)
	}
	return checkNames(workspace, name)
}

func target(workspace, name string) []string {
	if name == "" {
		return []string{"--", workspace}
	}
	return []string{"--", workspace, name}
}
