package toolcontract

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/devsy-org/devsy/internal/toolcontract"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

type outcome struct {
	stdout string
	stderr string
	exit   int
}

type tool struct {
	binary    string
	contract  toolcontract.Contract
	workspace string
	sshConfig string
	setupRun  string
}

var _ = ginkgo.Describe(
	"the contract for tools that call devsy",
	ginkgo.Label("tool-contract"),
	func() {
		var caller *tool
		var project string

		ginkgo.BeforeEach(func() {
			initialDir, err := os.Getwd()
			framework.ExpectNoError(err)
			f, err := framework.SetupDockerProvider(initialDir+"/bin", "docker")
			framework.ExpectNoError(err)
			contract, err := toolcontract.Load()
			framework.ExpectNoError(err)
			project = framework.CopyTestdata("tests/toolcontract/testdata", initialDir)
			caller = &tool{
				binary:    filepath.Join(f.DevsyBinDir, f.DevsyBinName),
				contract:  contract,
				workspace: "tool-contract",
				sshConfig: filepath.Join(ginkgo.GinkgoT().TempDir(), "ssh_config"),
			}
			ginkgo.DeferCleanup(func(ctx context.Context) {
				caller.succeed(ctx, "workspace", "delete", caller.workspace, "--ignore-not-found")
			})
		})

		ginkgo.It("creates, connects, stops, resumes and deletes", func(ctx context.Context) {
			caller.create(ctx, project)
			caller.inspect(ctx)
			caller.connect(ctx)
			caller.stopAndResume(ctx)
			caller.delete(ctx)
		}, ginkgo.SpecTimeout(framework.TimeoutLong()))

		ginkgo.It("creates once and refuses to reuse the workspace", func(ctx context.Context) {
			args := []string{
				workspaceCommand, "up", project, "--create-only", "--id", caller.workspace,
				"--ide-launch", "skip", "--ssh-config", caller.sshConfig, "--no-status",
			}
			first := lastObject(caller.succeed(ctx, args...))
			gomega.Expect(first["outcome"]).To(gomega.Equal("success"))
			caller.succeed(ctx, workspaceCommand, "stop", caller.workspace)
			for _, extra := range [][]string{nil, {"--detach"}} {
				refused := caller.run(ctx, append(args, extra...)...)
				gomega.Expect(refused.exit).NotTo(gomega.BeZero())
				gomega.Expect(refused.stderr).To(gomega.ContainSubstring("already exists"))
				caller.expectState(ctx, "Stopped")
			}
		}, ginkgo.SpecTimeout(framework.TimeoutLong()))

		ginkgo.It("forks only the reviewed workspace commit", func(ctx context.Context) {
			caller.create(ctx, project)
			const dest = "contract-fork"
			ginkgo.DeferCleanup(func(ctx context.Context) {
				caller.succeed(ctx, workspaceCommand, "delete", dest, "--ignore-not-found")
			})
			sha := strings.TrimSpace(
				caller.succeed(ctx, workspaceCommand, "ssh", caller.workspace, "--command",
					"git init -q && echo committed > version && git add -A && "+
						"git -c user.name=e2e -c user.email=e2e@example.com commit -qm start && "+
						"echo dirty > version && git rev-parse HEAD"),
			)
			folder := filepath.Join(ginkgo.GinkgoT().TempDir(), "fork")
			args := []string{
				workspaceCommand, "fork", caller.workspace, "--id", dest, "--to", "docker",
				"--workspace-folder", folder, "--require-commit",
			}
			refused := caller.run(ctx, append(args, strings.Repeat("a", 40))...)
			gomega.Expect(refused.exit).NotTo(gomega.BeZero())
			gomega.Expect(folder).NotTo(gomega.BeADirectory())
			out := lastObject(caller.succeed(ctx, append(args, sha)...))
			caller.expectOutput("forkResult", out)
			gomega.Expect(out["commit"]).To(gomega.Equal(sha))
			gomega.Expect(caller.succeed(ctx, workspaceCommand, "ssh", dest, "--command", "cat version")).
				To(
					gomega.Equal("committed\n"))
			gomega.Expect(caller.succeed(ctx, workspaceCommand, "ssh", caller.workspace, "--command", "cat version")).
				To(
					gomega.Equal("dirty\n"))
		}, ginkgo.SpecTimeout(framework.TimeoutLong()))

		ginkgo.It("streams workspace changes", func(ctx context.Context) {
			caller.create(ctx, project)
			caller.watch(ctx)
		}, ginkgo.SpecTimeout(framework.TimeoutLong()))

		ginkgo.It("runs an agent task", func(ctx context.Context) {
			caller.create(ctx, project)
			caller.startAgent(ctx)
			caller.checkInbox(ctx)
			caller.checkReviewedKeep(ctx)
			caller.expectEmptyInbox(ctx)
			caller.reviewAndKeep(ctx)
			caller.waitWithLongLog(ctx)
		}, ginkgo.SpecTimeout(framework.TimeoutLong()))

		ginkgo.It("discards only the reviewed agent change", func(ctx context.Context) {
			caller.create(ctx, project)
			caller.startAgent(ctx)
			caller.checkReviewedDiscard(ctx)
		}, ginkgo.SpecTimeout(framework.TimeoutLong()))

		ginkgo.It("stops waiting without stopping the agent", func(ctx context.Context) {
			caller.create(ctx, project)
			caller.succeed(ctx, "agent", "start", caller.workspace, "--name", "gated",
				"--task", "wait for a file", "--timeout", "2m",
				"--agent", "gated=until test -e /tmp/release-agent; do sleep 1; done")
			got := caller.run(ctx, "agent", "wait", caller.workspace, "gated", "--timeout", "500ms")
			gomega.Expect(got.exit).To(gomega.Equal(1), got.stderr)
			gomega.Expect(got.stdout).To(gomega.BeEmpty())
			gomega.Expect(lastObject(got.stderr)["code"]).To(gomega.Equal("deadline_exceeded"))
			gomega.Expect(caller.agentTask(ctx, "gated")["status"]).To(gomega.Equal("running"))
			caller.succeed(
				ctx,
				"workspace",
				"ssh",
				caller.workspace,
				"--command",
				"touch /tmp/release-agent",
			)
			caller.succeed(ctx, "agent", "wait", caller.workspace, "gated", "--timeout", "1m")
			caller.expectDone(ctx, "gated")
		}, ginkgo.SpecTimeout(framework.TimeoutLong()))

		ginkgo.It("replies to a built-in agent in its own session", func(ctx context.Context) {
			caller.create(ctx, project)
			caller.startBuiltInAgent(ctx)
			caller.replyToBuiltInAgent(ctx)
		}, ginkgo.SpecTimeout(framework.TimeoutLong()))
	},
)

func (t *tool) run(ctx context.Context, args ...string) outcome {
	var stdout, stderr bytes.Buffer
	//nolint:gosec // the binary under test
	command := exec.CommandContext(
		ctx,
		t.binary,
		append([]string{"--result-format", "json"}, args...)...,
	)
	command.Stdout, command.Stderr = &stdout, &stderr
	err := command.Run()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		framework.ExpectNoError(err)
	}
	return outcome{
		stdout: stdout.String(),
		stderr: stderr.String(),
		exit:   command.ProcessState.ExitCode(),
	}
}

func (t *tool) succeed(ctx context.Context, args ...string) string {
	got := t.run(ctx, args...)
	gomega.ExpectWithOffset(1, got.exit).To(gomega.Equal(0), "%v: %s", args, got.stderr)
	return got.stdout
}

func (t *tool) expectOutput(name string, value map[string]any) {
	gomega.ExpectWithOffset(1, t.contract.CheckOutput(name, value)).To(gomega.Succeed())
}

func (t *tool) expectFailure(got outcome, code string) {
	gomega.ExpectWithOffset(1, got.exit).
		To(gomega.Equal(t.contract.ErrorExitCodes[code]), got.stderr)
	envelope := lastObject(got.stderr)
	t.expectOutput("error", envelope)
	gomega.ExpectWithOffset(1, envelope["code"]).To(gomega.Equal(code))
}

func decode[T any](text string) T {
	var value T
	gomega.ExpectWithOffset(1, json.Unmarshal([]byte(text), &value)).To(gomega.Succeed(), text)
	return value
}

func lines(text string) []string {
	return strings.Split(strings.TrimSpace(text), "\n")
}

func lastObject(text string) map[string]any {
	all := lines(text)
	return decode[map[string]any](all[len(all)-1])
}

func (t *tool) create(ctx context.Context, project string) {
	result := lastObject(t.succeed(
		ctx,
		"--no-status", "workspace", "up", project,
		"--id", t.workspace, "--ide-launch", "skip", "--ssh-config", t.sshConfig,
	))
	t.expectOutput("upResult", result)
	gomega.Expect(result["kind"]).To(gomega.Equal("result"))
	gomega.Expect(result["outcome"]).To(gomega.Equal("success"))
	t.setupRun, _ = result["runId"].(string)
}

func (t *tool) inspect(ctx context.Context) {
	contexts := decode[[]map[string]any](t.succeed(ctx, "context", "list"))
	gomega.Expect(contexts).NotTo(gomega.BeEmpty())
	t.expectOutput("contextListEntry", contexts[0])

	t.expectOutput("workspaceListEntry", t.listed(ctx))
	described := decode[map[string]any](t.succeed(ctx, "workspace", "describe", t.workspace))
	t.expectOutput("workspaceListEntry", described)
	t.expectState(ctx, "Running")
}

func (t *tool) listed(ctx context.Context) map[string]any {
	entries := decode[[]map[string]any](t.succeed(ctx, "workspace", "list", "--skip-platform"))
	for _, entry := range entries {
		if entry["id"] == t.workspace {
			return entry
		}
	}
	return nil
}

func (t *tool) expectState(ctx context.Context, state string) {
	status := decode[map[string]any](t.succeed(ctx, "workspace", "status", t.workspace))
	t.expectOutput("workspaceStatus", status)
	gomega.ExpectWithOffset(1, status["state"]).To(gomega.Equal(state))
}

func (t *tool) connect(ctx context.Context) {
	got := t.run(ctx, "workspace", "ssh", t.workspace, "--command", "echo out; exit 7")
	gomega.Expect(got.exit).To(gomega.Equal(7), got.stderr)
	gomega.Expect(got.stdout).To(gomega.Equal("out\n"))

	//nolint:gosec // fixed arguments and a temporary ssh config
	command := exec.CommandContext(ctx, "ssh", "-F", t.sshConfig, "-o", "BatchMode=yes",
		t.workspace+t.contract.SSHHostSuffix, "echo out; exit 9")
	output, err := command.Output()
	var exit *exec.ExitError
	gomega.Expect(errors.As(err, &exit)).To(gomega.BeTrue(), "%v", err)
	gomega.Expect(exit.ExitCode()).To(gomega.Equal(9), string(exit.Stderr))
	gomega.Expect(string(output)).To(gomega.Equal("out\n"))
}

func (t *tool) stopAndResume(ctx context.Context) {
	for _, line := range lines(t.succeed(ctx, "workspace", "stop", t.workspace)) {
		t.expectOutput("statusLine", decode[map[string]any](line))
	}
	t.expectState(ctx, "Stopped")
	t.expectFailure(
		t.run(ctx, "workspace", "ssh", t.workspace, "--command", "true", "--no-start"),
		"workspace_not_running",
	)
	t.succeed(ctx, "--no-status", "workspace", "up", t.workspace,
		"--ide-launch", "skip", "--ssh-config", t.sshConfig)
	t.expectState(ctx, "Running")
}

func (t *tool) delete(ctx context.Context) {
	t.succeed(ctx, "workspace", "delete", t.workspace)
	gomega.Expect(t.listed(ctx)).To(gomega.BeNil())
	for _, verb := range []string{"status", "stop", "delete"} {
		t.expectFailure(t.run(ctx, "workspace", verb, t.workspace), "workspace_not_found")
	}
	t.succeed(ctx, "workspace", "delete", t.workspace, "--ignore-not-found")
}

func (t *tool) waitWithLongLog(ctx context.Context) {
	const task = "long-log"
	t.succeed(
		ctx,
		"agent",
		"start",
		t.workspace,
		"--name",
		task,
		"--task",
		"write a log",
		"--agent",
		`logger=echo first; yes 12345678901234567890123456789012 | head -n 9000; echo last`,
	)
	t.succeed(ctx, "agent", "wait", t.workspace, task)
	log := t.succeed(ctx, "agent", "logs", t.workspace, task)
	gomega.Expect(log).To(gomega.HavePrefix("first\n"))
	gomega.Expect(strings.Count(log, "\n")).To(gomega.Equal(9002))
	gomega.Expect(log).To(gomega.HaveSuffix("last\n"))
}

func (t *tool) startAgent(ctx context.Context) {
	t.succeed(ctx, "workspace", "ssh", t.workspace, "--command",
		"git init -q && git add -A && "+
			"git -c user.name=e2e -c user.email=e2e@example.com commit -qm start")
	bad := t.run(
		ctx,
		"agent",
		"start",
		t.workspace,
		"--task",
		"must not run",
		"--name",
		standInTask,
		"--agent",
		standInTask+"=touch unexpected",
		"--require-setup=00000000-0000-4000-8000-000000000000",
	)
	gomega.Expect(bad.exit).NotTo(gomega.BeZero())
	gomega.Expect(t.setupRun).NotTo(gomega.BeEmpty())
	started := decode[map[string]any](t.succeed(ctx, "agent", "start", t.workspace,
		"--require-setup", t.setupRun, "--setup-timeout", "1m",
		"--task", "write a file", "--name", standInTask,
		"--agent", standInTask+"=echo done > result.txt"))
	t.expectOutput("agentTask", started)
	waited := decode[map[string]any](
		t.succeed(ctx, "agent", "wait", t.workspace, standInTask, "--timeout", "1m"),
	)
	t.expectOutput("agentTask", waited)
	gomega.Expect(waited["name"]).To(gomega.Equal(standInTask))
	gomega.Expect(waited["status"]).To(gomega.Equal("done"))
}

const (
	claudeStandIn = `#!/bin/sh
printf '{"type":"system","subtype":"init","session_id":"stand-in-session"}\n'
printf '%s\n' "$*" >> calls.txt
case "$*" in
*--resume*) reply='done' ;;
*) reply='` + claudeQuestion + `' ;;
esac
printf '{"type":"result","result":"%s"}\n' "$reply"
`
	claudeQuestion = `<devsy-question>{\"question\":\"Which?\",` +
		`\"options\":[\"a\",\"b\"]}</devsy-question>`
)

func (t *tool) startBuiltInAgent(ctx context.Context) {
	install := "echo " + base64.StdEncoding.EncodeToString([]byte(claudeStandIn)) +
		" | base64 -d > /tmp/claude && chmod +x /tmp/claude && " +
		"$(command -v sudo) mv /tmp/claude /usr/local/bin/claude"
	t.succeed(ctx, "workspace", "ssh", t.workspace, "--command", install)
	t.succeed(ctx, "agent", "start", t.workspace,
		"--task", "write a file", "--name", "built-in", "--agent", "claude")
	gomega.Eventually(func(g gomega.Gomega) {
		task := t.agentTask(ctx, "built-in")
		g.Expect(task["status"]).To(gomega.Equal("waiting"), "%v", task)
		g.Expect(task["question"]).To(gomega.Equal("Which?"))
		g.Expect(task["questionId"]).To(gomega.HavePrefix("built-in-1-"))
		g.Expect(task["options"]).To(gomega.Equal([]any{"a", "b"}))
	}).WithContext(ctx).WithPolling(time.Second).WithTimeout(time.Minute).Should(gomega.Succeed())
}

func (t *tool) replyToBuiltInAgent(ctx context.Context) {
	result := t.run(ctx, "agent", "wait", t.workspace, "built-in", "--timeout", "1m")
	gomega.Expect(result.exit).To(gomega.Equal(1), result.stderr)
	waiting := decode[map[string]any](result.stdout)
	t.expectOutput("agentTask", waiting)
	gomega.Expect(waiting["status"]).To(gomega.Equal("waiting"))
	gomega.Expect(waiting["question"]).To(gomega.Equal("Which?"))
	asked, ok := waiting["questionId"].(string)
	gomega.Expect(ok).To(gomega.BeTrue())
	t.succeed(ctx, "agent", "answer", t.workspace, "now the tests",
		"--name", "built-in", "--question-id", asked)
	t.expectDone(ctx, "built-in")
	calls := t.succeed(ctx, "workspace", "ssh", t.workspace, "--command", "cat calls.txt")
	gomega.Expect(calls).To(gomega.ContainSubstring("--resume stand-in-session"))
	gomega.Expect(calls).To(gomega.ContainSubstring("-- now the tests"))
}

func (t *tool) expectDone(ctx context.Context, name string) {
	gomega.Eventually(func(g gomega.Gomega) {
		task := t.agentTask(ctx, name)
		g.Expect(task["status"]).To(gomega.Equal("done"), "%v", task)
	}).WithContext(ctx).WithPolling(time.Second).WithTimeout(time.Minute).Should(gomega.Succeed())
}

func (t *tool) agentTask(ctx context.Context, name string) map[string]any {
	tasks := decode[[]map[string]any](t.succeed(ctx, "agent", "status", t.workspace, name))
	gomega.Expect(tasks).To(gomega.HaveLen(1))
	t.expectOutput("agentTask", tasks[0])
	return tasks[0]
}

func (t *tool) reviewAndKeep(ctx context.Context) {
	gomega.Expect(t.succeed(ctx, "agent", "diff", t.workspace, standInTask)).
		To(gomega.ContainSubstring("result.txt"))
	kept := decode[map[string]any](t.succeed(ctx, "agent", "keep", t.workspace, standInTask))
	t.expectOutput("agentTask", kept)
	gomega.Expect(kept["kept"]).To(gomega.BeTrue())
}
