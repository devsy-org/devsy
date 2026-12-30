package devsy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

type conformanceCase struct {
	Name      string            `json:"name"`
	Operation string            `json:"operation"`
	Input     conformanceInput  `json:"input"`
	Client    conformanceClient `json:"client"`
	Replies   []fakeReply       `json:"replies"`
	Calls     [][]string        `json:"calls"`
	Result    json.RawMessage   `json:"result"`
	Error     *conformanceError `json:"error"`
	Stderr    *string           `json:"stderr"`
}

type conformanceInput struct {
	Name                string            `json:"name"`
	Workspace           string            `json:"workspace"`
	Group               AgentInboxGroup   `json:"group"`
	Session             string            `json:"session"`
	Source              string            `json:"source"`
	Provider            string            `json:"provider"`
	Devcontainer        string            `json:"devcontainer"`
	Config              string            `json:"config"`
	MachineProfile      string            `json:"machineProfile"`
	Env                 map[string]string `json:"env"`
	ExpiresAfterSeconds int               `json:"expiresAfterSeconds"`
	DeleteOnExpiry      bool              `json:"deleteOnExpiry"`
	Force               bool              `json:"force"`
	TrustSource         bool              `json:"trustSource"`
	Args                []string          `json:"args"`
	Cwd                 string            `json:"cwd"`
	Task                string            `json:"task"`
	TaskName            string            `json:"taskName"`
	Agents              []string          `json:"agents"`
	CandidateProviders  map[string]string `json:"candidateProviders"`
	Tries               int               `json:"tries"`
	TestCommand         string            `json:"testCommand"`
	Candidate           string            `json:"candidate"`
	Other               string            `json:"other"`
	Branch              string            `json:"branch"`
	ReviewID            string            `json:"reviewId"`
	ID                  string            `json:"id"`
	Folder              string            `json:"folder"`
	Commit              string            `json:"commit"`
	Agent               string            `json:"agent"`
	Answer              string            `json:"answer"`
	Directory           string            `json:"directory"`
	RequestID           string            `json:"requestId"`
	RunID               string            `json:"runId"`
	TimeoutMS           int64             `json:"timeoutMs"`
	RequireTree         string            `json:"requireTree"`
	Providers           []string          `json:"providers"`
	Parallel            int               `json:"parallel"`
	Setup               *conformanceSetup `json:"setup"`
}

type conformanceSetup struct {
	RunID     string `json:"runId"`
	TimeoutMS int64  `json:"timeoutMs"`
}

type conformanceClient struct {
	Home                 string `json:"home"`
	Context              string `json:"context"`
	ShareHostCredentials bool   `json:"shareHostCredentials"`
}

type conformanceError struct {
	Code        string `json:"code"`
	Message     string `json:"message"`
	ExitCode    int    `json:"exitCode"`
	CommandExit int    `json:"commandExit"`
	Invalid     bool   `json:"invalid"`
}

type conformanceOutcome struct {
	result any
	stderr bytes.Buffer
}

func TestConformance(t *testing.T) {
	runConformance(t, "cases.json")
}

func TestAgentSetupConformance(t *testing.T) {
	runConformance(t, "agent-setup.json")
}

func TestDiscardConformance(t *testing.T) {
	runConformance(t, "discard-cases.json")
}

func TestInboxConformance(t *testing.T) {
	runConformance(t, "inbox-cases.json")
}

func TestStartupPlanConformance(t *testing.T) {
	runConformance(t, "startup-plan-cases.json")
}

func TestCompareMatrixConformance(t *testing.T) {
	runConformance(t, "matrix.json")
}

func TestCompareMatrixPreservesDeadline(t *testing.T) {
	script := newScript(t, nil)
	client, err := New(Options{Binary: os.Args[0], Env: append(os.Environ(), fakeDir+"="+script)})
	check(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 0)
	defer cancel()
	result, err := client.CompareMatrix(ctx, "demo", "a", CompareMatrixOptions{
		RequireTree: strings.Repeat("a", 40),
		Providers:   []string{"incus"},
		TestCommand: "make test",
	})
	if result != nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("want deadline exceeded without verdict, got (%+v, %v)", result, err)
	}
	expectCalls(t, script, [][]string{})
}

func runConformance(t *testing.T, path string) {
	t.Helper()
	data, err := fs.ReadFile(os.DirFS("../conformance"), path)
	check(t, err)
	runConformanceCases(t, data)
}

func TestSetupConformance(t *testing.T) {
	data, err := os.ReadFile("../conformance/setup-status.json")
	check(t, err)
	runConformanceCases(t, data)
}

func runConformanceCases(t *testing.T, data []byte) {
	t.Helper()
	var cases []conformanceCase
	check(t, json.Unmarshal(data, &cases))
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) { runCase(t, c) })
	}
}

func TestForkConformance(t *testing.T) {
	data, err := os.ReadFile("../conformance/fork-cases.json")
	check(t, err)
	cwd, err := os.Getwd()
	check(t, err)
	path, err := json.Marshal(filepath.Join(cwd, "fork checkout"))
	check(t, err)
	escaped, err := json.Marshal(string(path))
	check(t, err)
	fixture := strings.NewReplacer(
		`\"@checkout@\"`, string(escaped[1:len(escaped)-1]),
		`@checkout@`, string(path[1:len(path)-1]),
	).Replace(string(data))
	var cases []conformanceCase
	check(t, json.Unmarshal([]byte(fixture), &cases))
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) { runCase(t, c) })
	}
}

func runCase(t *testing.T, c conformanceCase) {
	t.Helper()
	script := newScript(t, c.Replies)
	client, err := New(Options{
		Binary:               os.Args[0],
		Home:                 c.Client.Home,
		Context:              c.Client.Context,
		ShareHostCredentials: c.Client.ShareHostCredentials,
		Env:                  append(os.Environ(), fakeDir+"="+script),
	})
	check(t, err)

	var outcome conformanceOutcome
	err = operate(context.Background(), client, c, &outcome)

	expectError(t, err, c.Error)
	expectCalls(t, script, c.Calls)
	if c.Stderr != nil && outcome.stderr.String() != *c.Stderr {
		t.Fatalf("stderr = %q, want %q", outcome.stderr.String(), *c.Stderr)
	}
	if c.Result != nil {
		expectResult(t, outcome.result, c.Result)
	}
}

func TestAgentStartRejectsFractionalSetupWait(t *testing.T) {
	client, err := New(Options{Binary: os.Args[0]})
	check(t, err)
	task, err := client.AgentStart(t.Context(), AgentStartOptions{
		Workspace: "ws", Task: "review", Agent: "codex",
		Setup: &AgentSetupOptions{RunID: "run-one", Timeout: time.Microsecond},
	})
	if task != nil || err == nil || !strings.Contains(err.Error(), "milliseconds") {
		t.Fatalf("got (%+v, %v), want an invalid setup timeout error", task, err)
	}
}

func TestSetupStatusRejectsFractionalMilliseconds(t *testing.T) {
	client, err := New(Options{Binary: os.Args[0]})
	check(t, err)
	verdict, err := client.SetupStatus(t.Context(), "ws", "run-one", SetupStatusOptions{
		Timeout: time.Microsecond,
	})
	if verdict != nil || err == nil || !strings.Contains(err.Error(), "milliseconds") {
		t.Fatalf("got (%+v, %v), want an invalid timeout error", verdict, err)
	}
}

func TestPoolWaitRejectsFractionalMilliseconds(t *testing.T) {
	client, err := New(Options{Binary: os.Args[0]})
	check(t, err)
	_, err = client.PoolWait(
		t.Context(),
		"builds",
		"session",
		PoolWaitOptions{Timeout: time.Microsecond},
	)
	if err == nil || !strings.Contains(err.Error(), "milliseconds") {
		t.Fatalf("fractional milliseconds could turn into an unlimited wait: %v", err)
	}
}

func TestPoolWaitPreservesCancellation(t *testing.T) {
	script := newScript(t, nil)
	client, err := New(Options{
		Binary: os.Args[0],
		Env:    append(os.Environ(), fakeDir+"="+script),
	})
	check(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	record, err := client.PoolWaitByRequest(
		ctx,
		"builds",
		"request",
		PoolWaitOptions{Timeout: 1500 * time.Millisecond},
	)
	if record != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf(
			"pool wait returned (%+v, %v), want context cancellation without a session",
			record,
			err,
		)
	}
	expectCalls(t, script, [][]string{})
}

const nameKey = "name"

type operation func(context.Context, *Client, conformanceInput, *conformanceOutcome) error

var operations = map[string]operation{
	"workspaceStartupPlan": func(ctx context.Context, c *Client, in conformanceInput, o *conformanceOutcome) error {
		result, err := c.WorkspaceStartupPlan(ctx, in.Folder, WorkspaceStartupPlanOptions{
			Config: in.Config,
		})
		o.result = result
		return err
	},
	"agentInbox": func(ctx context.Context, c *Client, in conformanceInput, o *conformanceOutcome) error {
		result, err := c.AgentInbox(ctx, AgentInboxOptions{
			Workspace: in.Workspace,
			Group:     in.Group,
		})
		o.result = result
		return err
	},
	"agentWait":     agentWaitOperation,
	"compare":       compareOperation,
	"compareStatus": compareStatusOperation,
	"compareCheck":  compareCheckOperation,
	"compareMatrix": compareMatrixOperation,
	"compareDiff": func(ctx context.Context, c *Client, in conformanceInput, o *conformanceOutcome) error {
		diff, err := c.CompareDiff(ctx, in.Name, in.Candidate, in.Other)
		o.result = diff
		return err
	},
	"compareKeep": func(ctx context.Context, c *Client, in conformanceInput, _ *conformanceOutcome) error {
		return c.CompareKeep(ctx, in.Name, in.Candidate, in.Branch)
	},
	"compareDelete": func(ctx context.Context, c *Client, in conformanceInput, _ *conformanceOutcome) error {
		return c.CompareDelete(ctx, in.Name, DeleteOptions{Force: in.Force})
	},
	"setupStatus": func(ctx context.Context, c *Client, in conformanceInput, o *conformanceOutcome) error {
		verdict, err := c.SetupStatus(ctx, in.Name, in.RunID, SetupStatusOptions{
			Timeout: time.Duration(in.TimeoutMS) * time.Millisecond,
		})
		o.result = verdict
		return err
	},
	"status": func(ctx context.Context, c *Client, in conformanceInput, o *conformanceOutcome) error {
		state, err := c.Status(ctx, in.Name)
		o.result = state
		return err
	},
	"list": func(ctx context.Context, c *Client, _ conformanceInput, o *conformanceOutcome) error {
		list, err := c.List(ctx)
		names := []map[string]string{}
		for _, entry := range list {
			names = append(
				names,
				map[string]string{nameKey: entry.Name, "provider": entry.Provider},
			)
		}
		o.result = names
		return err
	},
	"stop": func(ctx context.Context, c *Client, in conformanceInput, _ *conformanceOutcome) error {
		return c.Stop(ctx, in.Name)
	},
	"delete": func(ctx context.Context, c *Client, in conformanceInput, _ *conformanceOutcome) error {
		return c.Delete(ctx, in.Name, DeleteOptions{Force: in.Force})
	},
	"poolList": func(ctx context.Context, c *Client, in conformanceInput, o *conformanceOutcome) error {
		list, err := c.PoolList(ctx, in.Name)
		o.result = list
		return err
	},
	"poolStatus": func(ctx context.Context, c *Client, in conformanceInput, o *conformanceOutcome) error {
		record, err := c.PoolStatus(ctx, in.Name, in.Session)
		o.result = record
		return err
	},
	"poolStatusByRequest": func(ctx context.Context, c *Client, in conformanceInput, o *conformanceOutcome) error {
		record, err := c.PoolStatusByRequest(ctx, in.Name, in.RequestID)
		o.result = record
		return err
	},
	"poolWait": func(ctx context.Context, c *Client, in conformanceInput, o *conformanceOutcome) error {
		opts := PoolWaitOptions{Timeout: time.Duration(in.TimeoutMS) * time.Millisecond}
		record, err := c.PoolWait(ctx, in.Name, in.Session, opts)
		o.result = record
		return err
	},
	"poolWaitByRequest": func(ctx context.Context, c *Client, in conformanceInput, o *conformanceOutcome) error {
		opts := PoolWaitOptions{Timeout: time.Duration(in.TimeoutMS) * time.Millisecond}
		record, err := c.PoolWaitByRequest(ctx, in.Name, in.RequestID, opts)
		o.result = record
		return err
	},
	"create":      createOperation,
	"agentStart":  agentStartOperation,
	"agentStatus": agentStatusOperation,
	"agentAnswer": agentAnswerOperation,
	"agentDiff": func(ctx context.Context, c *Client, in conformanceInput, o *conformanceOutcome) error {
		diff, err := c.AgentDiff(ctx, in.Name, "")
		o.result = diff
		return err
	},
	"agentReview": func(ctx context.Context, c *Client, in conformanceInput, o *conformanceOutcome) error {
		review, err := c.AgentReview(ctx, in.Name, in.TaskName)
		o.result = review
		return err
	},
	"agentKeep":         agentKeepOperation,
	"agentKeepReviewed": agentKeepReviewedOperation,
	"agentDiscardReviewed": func(ctx context.Context, c *Client, in conformanceInput, o *conformanceOutcome) error {
		receipt, err := c.AgentDiscardReviewed(ctx, in.Name, in.TaskName, in.ReviewID)
		o.result = receipt
		return err
	},
	"verifyGoal": func(ctx context.Context, c *Client, in conformanceInput, o *conformanceOutcome) error {
		verdict, err := c.VerifyGoal(ctx, in.Directory)
		o.result = verdict
		return err
	},
	"fork": func(ctx context.Context, c *Client, in conformanceInput, o *conformanceOutcome) error {
		result, err := c.Fork(ctx, ForkOptions{
			Source:   in.Source,
			ID:       in.ID,
			Provider: in.Provider,
			Folder:   in.Folder,
			Commit:   in.Commit,
		})
		o.result = result
		return err
	},
	"start": func(ctx context.Context, c *Client, in conformanceInput, o *conformanceOutcome) error {
		workspace, err := c.Start(ctx, in.Name, StartOptions{TrustSource: in.TrustSource})
		o.result = workspaceFields(workspace)
		return err
	},
	"exec": func(ctx context.Context, c *Client, in conformanceInput, o *conformanceOutcome) error {
		return c.Exec(ctx, in.Name, Command{
			Args: in.Args, Dir: in.Cwd, Env: in.Env, Stderr: &o.stderr,
		})
	},
}

func agentStartOperation(
	ctx context.Context, c *Client, in conformanceInput, o *conformanceOutcome,
) error {
	var setup *AgentSetupOptions
	if in.Setup != nil {
		setup = &AgentSetupOptions{
			RunID: in.Setup.RunID, Timeout: time.Duration(in.Setup.TimeoutMS) * time.Millisecond,
		}
	}
	task, err := c.AgentStart(ctx, AgentStartOptions{
		Workspace: in.Name, Task: in.Task, Agent: in.Agent, Setup: setup,
	})
	o.result = taskFields(task)
	return err
}

func agentStatusOperation(
	ctx context.Context, c *Client, in conformanceInput, o *conformanceOutcome,
) error {
	tasks, err := c.AgentStatus(ctx, in.Name, "")
	fields := make([]agentTaskFields, len(tasks))
	for i := range tasks {
		fields[i] = taskFields(&tasks[i])
	}
	o.result = fields
	return err
}

func agentAnswerOperation(
	ctx context.Context, c *Client, in conformanceInput, o *conformanceOutcome,
) error {
	task, err := c.AgentAnswer(ctx, in.Name, in.Answer, AgentAnswerOptions{})
	o.result = taskFields(task)
	return err
}

func agentKeepOperation(
	ctx context.Context, c *Client, in conformanceInput, o *conformanceOutcome,
) error {
	task, err := c.AgentKeep(ctx, in.Name, AgentKeepOptions{Branch: in.Branch, Source: in.Source})
	o.result = taskFields(task)
	return err
}

func agentKeepReviewedOperation(
	ctx context.Context, c *Client, in conformanceInput, o *conformanceOutcome,
) error {
	opts := AgentKeepOptions{Name: in.TaskName, Branch: in.Branch, Source: in.Source}
	task, err := c.AgentKeepReviewed(ctx, in.Name, in.ReviewID, opts)
	o.result = taskFields(task)
	return err
}

type agentTaskFields struct {
	Workspace   string `json:"workspace"`
	Name        string `json:"name"`
	Status      string `json:"status"`
	Branch      string `json:"branch"`
	DeliveredTo string `json:"deliveredTo"`
	Unreachable string `json:"unreachable,omitempty"`
	Turn        *int   `json:"turn,omitempty"`
	ExitCode    *int   `json:"exitCode,omitempty"`
}

func taskFields(task *AgentTask) agentTaskFields {
	if task == nil {
		return agentTaskFields{}
	}
	return agentTaskFields{
		Workspace: task.Workspace, Name: task.Name, Status: task.Status,
		Branch: task.KeptBranch, DeliveredTo: task.DeliveredTo,
		Unreachable: task.Unreachable, Turn: task.Turn, ExitCode: task.ExitCode,
	}
}

type waitFields struct {
	Workspace  string   `json:"workspace"`
	Name       string   `json:"name"`
	Status     string   `json:"status"`
	Question   string   `json:"question"`
	QuestionID string   `json:"questionId"`
	Options    []string `json:"options"`
	Error      string   `json:"error"`
}

func agentWaitOperation(
	ctx context.Context, c *Client, in conformanceInput, o *conformanceOutcome,
) error {
	task, err := c.AgentWait(ctx, in.Name, in.TaskName)
	if task != nil {
		if task.Options == nil {
			task.Options = []string{}
		}
		o.result = waitFields{
			Workspace:  task.Workspace,
			Name:       task.Name,
			Status:     task.Status,
			Question:   task.Question,
			QuestionID: task.QuestionID,
			Options:    task.Options,
			Error:      task.Error,
		}
	}
	return err
}

func TestConformanceAgentWaitCancellation(t *testing.T) {
	script := newScript(t, nil)
	client, err := New(Options{Binary: os.Args[0], Env: append(os.Environ(), fakeDir+"="+script)})
	check(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	task, err := client.AgentWait(ctx, "ws", "fix")
	if task != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("AgentWait() = %#v, %v; want context cancellation", task, err)
	}
	expectCalls(t, script, [][]string{})
}

func compareOperation(
	ctx context.Context, c *Client, in conformanceInput, o *conformanceOutcome,
) error {
	result, err := c.Compare(ctx, CompareOptions{
		Name: in.Name, Source: in.Source, Task: in.Task, Agents: in.Agents, Tries: in.Tries,
		TestCommand: in.TestCommand, TrustSource: in.TrustSource,
		Provider: in.Provider, CandidateProviders: in.CandidateProviders,
	})
	o.result = comparisonCandidates(result)
	return err
}

func compareCheckOperation(
	ctx context.Context, c *Client, in conformanceInput, o *conformanceOutcome,
) error {
	result, err := c.CompareCheck(ctx, in.Name, in.Candidate, CompareCheckOptions{
		Provider: in.Provider, TestCommand: in.TestCommand,
		Timeout: time.Duration(in.TimeoutMS) * time.Millisecond,
	})
	o.result = result
	return err
}

func compareMatrixOperation(
	ctx context.Context, c *Client, in conformanceInput, o *conformanceOutcome,
) error {
	result, err := c.CompareMatrix(ctx, in.Name, in.Candidate, CompareMatrixOptions{
		RequireTree: in.RequireTree, Providers: in.Providers, TestCommand: in.TestCommand,
		Parallel: in.Parallel, Timeout: time.Duration(in.TimeoutMS) * time.Millisecond,
	})
	o.result = result
	return err
}

func compareStatusOperation(
	ctx context.Context, c *Client, in conformanceInput, o *conformanceOutcome,
) error {
	result, err := c.CompareStatus(ctx, in.Name)
	o.result = comparisonCandidates(result)
	return err
}

type comparisonCandidate struct {
	ID       string `json:"id"`
	State    string `json:"state"`
	Provider string `json:"provider,omitempty"`
}

func comparisonCandidates(result *Comparison) []comparisonCandidate {
	if result == nil {
		return nil
	}
	candidates := make([]comparisonCandidate, 0, len(result.Candidates))
	for _, candidate := range result.Candidates {
		candidates = append(candidates, comparisonCandidate{
			ID: candidate.ID, State: candidate.State, Provider: candidate.Provider,
		})
	}
	return candidates
}

func createOperation(
	ctx context.Context,
	c *Client,
	in conformanceInput,
	o *conformanceOutcome,
) error {
	workspace, err := c.Create(ctx, CreateOptions{
		Name:           in.Name,
		Source:         in.Source,
		Provider:       in.Provider,
		Devcontainer:   in.Devcontainer,
		MachineProfile: in.MachineProfile,
		Env:            in.Env,
		ExpiresAfter:   time.Duration(in.ExpiresAfterSeconds) * time.Second,
		DeleteOnExpiry: in.DeleteOnExpiry,
		TrustSource:    in.TrustSource,
	})
	o.result = workspaceFields(workspace)
	return err
}

func operate(ctx context.Context, c *Client, test conformanceCase, o *conformanceOutcome) error {
	run, ok := operations[test.Operation]
	if !ok {
		return errors.New("unknown operation " + test.Operation)
	}
	return run(ctx, c, test.Input, o)
}

func workspaceFields(w *Workspace) any {
	if w == nil {
		return nil
	}
	fields := map[string]string{
		nameKey: w.Name, "containerId": w.ContainerID, "user": w.User, "folder": w.Folder,
	}
	if w.RunID != "" {
		fields["runId"] = w.RunID
	}
	return fields
}

func expectError(t *testing.T, err error, want *conformanceError) {
	t.Helper()
	switch {
	case want == nil:
		check(t, err)
	case !want.matches(err):
		t.Fatalf("got %#v, want %+v", err, *want)
	case want.Message != "" && !strings.Contains(err.Error(), want.Message):
		t.Fatalf("error = %q, want it to contain %q", err, want.Message)
	}
}

func (want *conformanceError) matches(err error) bool {
	var reported *Error
	var exit *ExitError
	isExit := errors.As(err, &exit)
	isReported := errors.As(err, &reported)
	if want.Invalid {
		return err != nil && !isReported && !isExit
	}
	if want.CommandExit != 0 {
		return isExit && exit.Code == want.CommandExit
	}
	return isReported && reported.Code == want.Code && reported.ExitCode == want.ExitCode
}

func expectCalls(t *testing.T, script string, want [][]string) {
	t.Helper()
	calls := [][]string{}
	data, err := fs.ReadFile(os.DirFS(script), fakeCalls)
	if !errors.Is(err, os.ErrNotExist) {
		check(t, err)
	}
	for line := range strings.Lines(string(data)) {
		var args []string
		check(t, json.Unmarshal([]byte(line), &args))
		calls = append(calls, args)
	}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("calls = %q\nwant    %q", calls, want)
	}
}

func expectResult(t *testing.T, got any, want json.RawMessage) {
	t.Helper()
	encoded, err := json.Marshal(got)
	check(t, err)
	var gotValue, wantValue any
	check(t, json.Unmarshal(encoded, &gotValue))
	check(t, json.Unmarshal(want, &wantValue))
	if !reflect.DeepEqual(gotValue, wantValue) {
		t.Fatalf("result = %s, want %s", encoded, want)
	}
}
