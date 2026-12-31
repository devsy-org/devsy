package exec

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/devsy-org/devsy/internal/docker"
	pkgconfig "github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/random"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

const (
	identityImage = "ghcr.io/devsy-org/test-images/go:1"
	identityFlag  = "--id-label"
	marker        = "/tmp/command-target"
)

var _ = ginkgo.Describe("managed Docker command identity", ginkgo.Label("exec"), func() {
	ginkgo.It("keeps commands on an existing Docker attachment", func(ctx context.Context) {
		name := "attached-" + random.String(12)
		label := "devsy.command.test=" + random.String(16)
		ws := attachCommandWorkspace(ctx, name, label)
		ws.startPeer(ctx, label)
		ws.expectOwner(ctx, nil)
		ws.expectOwner(ctx, []string{identityFlag, label})
		ws.expectRefusal(ctx, ws.peerLabel)

		commandDocker(ctx, "rename", ws.owner, name+"-original")
		commandDocker(ctx, "rename", ws.peer, name)
		ws.expectRefusal(ctx, label)
		gomega.Expect(commandDocker(ctx, "exec", ws.owner, "cat", marker)).
			To(gomega.Equal("exec\nreplay"))
		commandDocker(ctx, "rename", ws.peer, name+"-peer")
		commandDocker(ctx, "rename", ws.owner, name)
		commandDocker(ctx, "stop", ws.owner)
		ws.expectRefusal(ctx, label)
		gomega.Expect(commandDocker(ctx, "inspect", "--format", "{{.State.Status}}", ws.owner)).
			To(gomega.Equal("exited"))
	}, ginkgo.SpecTimeout(framework.TimeoutModerate()))

	ginkgo.It("executes and replays only on the saved custom container", func(ctx context.Context) {
		label := "devsy.command.test=" + random.String(16)
		ws := startCommandWorkspace(ctx, identityFlag, label)
		ws.startPeer(ctx, label)
		for _, extra := range [][]string{nil, {identityFlag, label}} {
			ws.expectOwner(ctx, extra)
		}
		ws.expectRefusal(ctx, ws.peerLabel)
		commandDocker(ctx, "stop", ws.owner)
		ws.expectRefusal(ctx, label)
		gomega.Expect(commandDocker(ctx, "inspect", "--format", "{{.State.Status}}", ws.owner)).
			To(gomega.Equal("exited"))
		commandDocker(ctx, "rm", "-v", ws.owner)
		ws.expectRefusal(ctx, label)
	}, ginkgo.SpecTimeout(framework.TimeoutModerate()))

	ginkgo.It(
		"does not replace the default workspace identity with a caller label",
		func(ctx context.Context) {
			ws := startCommandWorkspace(ctx)
			ws.startPeer(ctx, "devsy.command.test="+random.String(16))
			ws.expectRefusal(ctx, ws.peerLabel)
			ws.expectOwner(ctx, nil)
		},
		ginkgo.SpecTimeout(framework.TimeoutModerate()),
	)
})

type commandWorkspace struct {
	client    *framework.Framework
	folder    string
	owner     string
	peer      string
	peerLabel string
}

func commandClient() *framework.Framework {
	t := ginkgo.GinkgoT()
	t.Setenv(pkgconfig.EnvHome, t.TempDir())
	cwd, err := os.Getwd()
	framework.ExpectNoError(err)
	f, err := framework.SetupDockerProvider(filepath.Join(cwd, "bin"), "docker")
	framework.ExpectNoError(err)
	return f
}

func attachCommandWorkspace(ctx context.Context, name, label string) *commandWorkspace {
	f := commandClient()
	metadata := `devcontainer.metadata=[{"postCreateCommand":"echo replay >> ` + marker + `"}]`
	owner := commandDocker(ctx, "run", "-d", "--network=none", "--name", name,
		"--label", label, "--label", metadata, identityImage, "sleep", "infinity")
	ginkgo.DeferCleanup(func(ctx context.Context) { commandDocker(ctx, "rm", "-fv", owner) })
	ginkgo.DeferCleanup(f.DevsyWorkspaceDelete, name, "--force")
	framework.ExpectNoError(f.DevsyUp(ctx, name, "--source", "container:"+name,
		"--wait-for", "postCreateCommand", "--disable-daemon"))
	return &commandWorkspace{client: f, folder: name, owner: owner}
}

func startCommandWorkspace(ctx context.Context, labels ...string) *commandWorkspace {
	f := commandClient()
	t := ginkgo.GinkgoT()
	name := "command-" + random.String(12)
	folder := filepath.Join(t.TempDir(), name)
	framework.ExpectNoError(os.Mkdir(folder, 0o700))
	data := `{"image":"` + identityImage + `","workspaceFolder":"/tmp",` +
		`"postCreateCommand":"echo replay >> ` + marker + `"}`
	framework.ExpectNoError(
		os.WriteFile(filepath.Join(folder, ".devcontainer.json"), []byte(data), 0o600),
	)
	ginkgo.DeferCleanup(f.DevsyWorkspaceDelete, name, "--force")
	args := []string{folder, "--id", name, "--wait-for", "postCreateCommand", "--disable-daemon"}
	framework.ExpectNoError(f.DevsyUp(ctx, append(args, labels...)...))
	workspace, err := f.FindWorkspace(ctx, name)
	framework.ExpectNoError(err)
	filter := pkgconfig.DevcontainerIDLabel + "=" + workspace.UID
	if len(labels) != 0 {
		filter = labels[1]
	}
	return &commandWorkspace{client: f, folder: folder, owner: trackCommandOwner(ctx, filter)}
}

func trackCommandOwner(ctx context.Context, filter string) string {
	ids := strings.Fields(commandDocker(ctx, "ps", "-q", "--no-trunc", "--filter", "label="+filter))
	gomega.Expect(ids).To(gomega.HaveLen(1))
	owner := ids[0]
	ginkgo.DeferCleanup(func(ctx context.Context) {
		if commandDocker(ctx, "ps", "-aq", "--filter", "id="+owner) != "" {
			commandDocker(ctx, "rm", "-fv", owner)
		}
	})
	return owner
}

func (ws *commandWorkspace) startPeer(ctx context.Context, label string) {
	ws.peerLabel = "devsy.command.peer=" + random.String(16)
	ws.peer = commandDocker(ctx, "run", "-d", "--network=none", "--label", label,
		"--label", ws.peerLabel, identityImage, "sleep", "infinity")
	ginkgo.DeferCleanup(func(ctx context.Context) { commandDocker(ctx, "rm", "-fv", ws.peer) })
}

func (ws *commandWorkspace) commands(extra []string) [][]string {
	args := append([]string{cmdWorkspace, execCommand, workspaceFolderFlag, ws.folder}, extra...)
	return [][]string{
		append(args, "--", "sh", "-c", "echo exec >> "+marker),
		append([]string{"internal", "run-user-commands", workspaceFolderFlag, ws.folder}, extra...),
	}
}

func (ws *commandWorkspace) expectOwner(ctx context.Context, extra []string) {
	commandDocker(ctx, "exec", ws.owner, "rm", marker)
	for _, args := range ws.commands(extra) {
		_, stderr, err := ws.client.ExecCommandCapture(ctx, args)
		framework.ExpectNoError(err, stderr)
	}
	gomega.Expect(commandDocker(ctx, "exec", ws.owner, "cat", marker)).
		To(gomega.Equal("exec\nreplay"))
	commandDocker(ctx, "exec", ws.peer, "test", "!", "-e", marker)
}

func (ws *commandWorkspace) expectRefusal(ctx context.Context, label string) {
	for _, args := range ws.commands([]string{identityFlag, label}) {
		_, _, err := ws.client.ExecCommandCapture(ctx, args)
		gomega.Expect(err).To(gomega.HaveOccurred())
	}
	commandDocker(ctx, "exec", ws.peer, "test", "!", "-e", marker)
}

func commandDocker(ctx context.Context, args ...string) string {
	ginkgo.GinkgoHelper()
	var out bytes.Buffer
	helper := docker.DockerHelper{DockerCommand: "docker"}
	err := helper.Run(ctx, args, docker.Streams{Stdout: &out, Stderr: ginkgo.GinkgoWriter})
	framework.ExpectNoError(err, "docker %v", args)
	return strings.TrimSpace(out.String())
}
