package devsy

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWorkspaceLifecycle(t *testing.T) {
	binary := os.Getenv("DEVSY_SDK_E2E_BINARY")
	if binary == "" {
		t.Skip("set DEVSY_SDK_E2E_BINARY to a devsy CLI with a configured provider")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	client, err := New(Options{Binary: binary})
	check(t, err)
	const name = "sdk-e2e"
	project := t.TempDir()
	check(t, os.WriteFile(filepath.Join(project, ".devcontainer.json"),
		[]byte(`{"image":"mcr.microsoft.com/devcontainers/base:ubuntu"}`), 0o600))

	if _, err := client.Status(ctx, name); !errors.Is(err, ErrNotFound) {
		t.Fatalf("status before create: %v", err)
	}
	workspace, err := client.Create(ctx, CreateOptions{Name: name, Source: project})
	check(t, err)
	t.Cleanup(func() {
		_ = client.Delete(context.Background(), name, DeleteOptions{Force: true})
	})
	checkUser(ctx, t, client, workspace)
	if _, err := client.Create(
		ctx,
		CreateOptions{Name: name, Source: project},
	); !errors.Is(
		err,
		ErrExists,
	) {
		t.Fatalf("second create: %v", err)
	}
	checkUntrusted(ctx, t, client)
	checkExec(ctx, t, client, name)
	checkCopy(ctx, t, client, name)

	checkRestart(ctx, t, client, name)
	check(t, client.Delete(ctx, name, DeleteOptions{}))
}

func checkRestart(ctx context.Context, t *testing.T, client *Client, name string) {
	t.Helper()
	list, err := client.List(ctx)
	check(t, err)
	if len(list) == 0 || list[0].Name != name || list[0].Created.IsZero() {
		t.Fatalf("list = %+v", list)
	}
	check(t, client.Stop(ctx, name))
	if err := client.Exec(
		ctx,
		name,
		Command{Args: []string{noop}},
	); !errors.Is(
		err,
		ErrNotRunning,
	) {
		t.Fatalf("exec while stopped: %v", err)
	}
	_, err = client.Start(ctx, name, StartOptions{})
	check(t, err)
	state, err := client.Status(ctx, name)
	check(t, err)
	if state != StateRunning {
		t.Fatalf("state = %s", state)
	}
}

func checkUser(ctx context.Context, t *testing.T, client *Client, workspace *Workspace) {
	t.Helper()
	who, err := client.Output(ctx, workspace.Name, "id", "-un")
	check(t, err)
	if workspace.Folder == "" || strings.TrimSpace(string(who)) != workspace.User {
		t.Fatalf("commands run as %q in %+v", who, workspace)
	}
}

func checkUntrusted(ctx context.Context, t *testing.T, client *Client) {
	t.Helper()
	const name = "sdk-e2e-untrusted"
	project := t.TempDir()
	marker := filepath.Join(project, "ran")
	check(t, os.WriteFile(filepath.Join(project, ".devcontainer.json"),
		[]byte(`{"image":"mcr.microsoft.com/devcontainers/base:ubuntu",`+
			`"initializeCommand":"touch ran"}`), 0o600))
	t.Cleanup(func() {
		_ = client.Delete(context.Background(), name, DeleteOptions{Force: true})
	})

	opts := CreateOptions{Name: name, Source: project}
	if _, err := client.Create(ctx, opts); !errors.Is(err, ErrUntrusted) {
		t.Fatalf("create from an untrusted folder: %v", err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("an untrusted host command ran")
	}
	opts.TrustSource = true
	_, err := client.Create(ctx, opts)
	check(t, err)
	_, err = os.Stat(marker)
	check(t, err)
}

func checkExec(ctx context.Context, t *testing.T, client *Client, name string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	err := client.Exec(ctx, name, Command{
		Args:   []string{"sh", "-c", `cat; echo "$GREETING $PWD" >&2; exit 3`},
		Dir:    "/tmp",
		Env:    map[string]string{"GREETING": "it's me"},
		Stdin:  strings.NewReader("a\x00b"),
		Stdout: &stdout,
		Stderr: &stderr,
	})
	var exit *ExitError
	if !errors.As(err, &exit) || exit.Code != 3 {
		t.Fatalf("exec: %v", err)
	}
	if stdout.String() != "a\x00b" || stderr.String() != "it's me /tmp\n" {
		t.Fatalf("stdout = %q, stderr = %q", stdout.String(), stderr.String())
	}
}

func checkCopy(ctx context.Context, t *testing.T, client *Client, name string) {
	t.Helper()
	source := t.TempDir()
	check(t, os.MkdirAll(filepath.Join(source, "sub"), 0o750))
	check(t, os.WriteFile(filepath.Join(source, "sub", "a b.txt"), []byte("hello"), 0o600))

	check(t, client.CopyTo(ctx, name, source, "/tmp/copied dir"))
	back := filepath.Join(t.TempDir(), "back")
	check(t, client.CopyFrom(ctx, name, "/tmp/copied dir", back))
	expectContent(t, filepath.Join(back, "sub", "a b.txt"), "hello")

	check(t, client.CopyTo(ctx, name, filepath.Join(source, "sub", "a b.txt"), "one.txt"))
	single := filepath.Join(t.TempDir(), "one.txt")
	check(t, client.CopyFrom(ctx, name, "one.txt", single))
	expectContent(t, single, "hello")

	if err := client.CopyFrom(ctx, name, "/does/not/exist", single); err == nil {
		t.Fatal("expected an error for a missing path")
	}
	expectContent(t, single, "hello")

	credentials, err := client.Output(ctx, name, "sh", "-c",
		"git config --get credential.helper || true; printenv SSH_AUTH_SOCK || true")
	check(t, err)
	if len(bytes.TrimSpace(credentials)) != 0 {
		t.Fatalf("host credentials reached the workspace: %q", credentials)
	}
}

func expectContent(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(filepath.Clean(path))
	check(t, err)
	if string(got) != want {
		t.Fatalf("%s = %q", path, got)
	}
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestAgentQuestion(t *testing.T) {
	binary := os.Getenv("DEVSY_SDK_E2E_BINARY")
	if binary == "" {
		t.Skip("set DEVSY_SDK_E2E_BINARY to a devsy CLI with a configured provider")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	client, err := New(Options{Binary: binary})
	check(t, err)
	const name, task = "sdk-e2e-question", "asker"
	project := t.TempDir()
	check(t, os.WriteFile(filepath.Join(project, ".devcontainer.json"),
		[]byte(`{"image":"mcr.microsoft.com/devcontainers/base:ubuntu"}`), 0o600))
	t.Cleanup(func() {
		_ = client.Delete(context.Background(), name, DeleteOptions{Force: true})
	})
	_, err = client.Create(ctx, CreateOptions{Name: name, Source: project})
	check(t, err)
	commit := "git init -q && git add -A && " +
		"git -c user.name=e2e -c user.email=e2e@example.com commit -qm start"
	check(t, client.Exec(ctx, name, Command{Args: []string{"sh", "-c", commit}}))

	_, err = client.AgentStart(ctx, AgentStartOptions{
		Workspace: name, Name: task, Task: "write the answer", WaitingExit: 9,
		Agent: task + `=if [ "$DEVSY_TURN" = 1 ]; then echo 'Which?'; exit 9; fi; ` +
			`test "$DEVSY_ANSWER" = b && echo "$DEVSY_ANSWER" > answer.txt`,
	})
	check(t, err)
	asked, err := client.AgentWait(ctx, name, task)
	check(t, err)
	checkTurn(t, asked, turnResult{"waiting", 1, 9})
	if asked.Question != "Which?" || asked.QuestionID == "" {
		t.Fatalf("question = %q with ID %q", asked.Question, asked.QuestionID)
	}

	stale := *asked
	stale.QuestionID += "-stale"
	checkStaleAnswer(ctx, t, client, &stale)
	_, err = client.AgentAnswer(ctx, name, "b",
		AgentAnswerOptions{Name: task, QuestionID: asked.QuestionID})
	check(t, err)
	done, err := client.AgentWait(ctx, name, task)
	check(t, err)
	checkTurn(t, done, turnResult{"done", 2, 0})
	stale = *done
	stale.QuestionID = asked.QuestionID
	checkStaleAnswer(ctx, t, client, &stale)
}

type turnResult struct {
	status     string
	turn, exit int
}

func checkTurn(t *testing.T, task *AgentTask, want turnResult) {
	t.Helper()
	if task.Status != want.status || task.Turn == nil || *task.Turn != want.turn ||
		task.ExitCode == nil || *task.ExitCode != want.exit {
		t.Fatalf("turn %d: task = %+v", want.turn, task)
	}
}

func checkStaleAnswer(ctx context.Context, t *testing.T, client *Client, task *AgentTask) {
	t.Helper()
	_, err := client.AgentAnswer(ctx, task.Workspace, "b",
		AgentAnswerOptions{Name: task.Name, QuestionID: task.QuestionID})
	if err == nil || !strings.Contains(err.Error(), "no longer asking question") {
		t.Fatalf("stale answer: %v", err)
	}
	after, err := client.AgentWait(ctx, task.Workspace, task.Name)
	check(t, err)
	if after.Status != task.Status || *after.Turn != *task.Turn {
		t.Fatalf("stale answer changed the task: %+v", after)
	}
}
