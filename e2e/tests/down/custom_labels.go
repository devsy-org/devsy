package down

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/devsy-org/devsy/internal/docker"
	pkgconfig "github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/random"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

const (
	labelTestImage = "ghcr.io/devsy-org/test-images/go:1"
	labelFlag      = "--id-label"
	noDaemonFlag   = "--disable-daemon"
)

var _ = ginkgo.Describe("custom label workspace lifecycle", ginkgo.Label("down"), func() {
	ginkgo.It("stops and deletes only the recorded container", func(ctx context.Context) {
		folder := framework.CopyTestdataNoChdir("tests/down/testdata/docker")
		ws := startLabelWorkspace(ctx, folder, "devsy-down-"+random.String(12))
		ws.expectStatus(ctx, "Running")
		framework.ExpectNoError(ws.client.DevsyStop(ctx, ws.name))
		ws.expectStatus(ctx, "Stopped")
		framework.ExpectNoError(ws.client.DevsyWorkspaceDelete(ctx, ws.name))
		ws.expectOnlyPeer(ctx)
	}, ginkgo.SpecTimeout(framework.TimeoutModerate()))

	ginkgo.It("force deletes the recorded Compose project", func(ctx context.Context) {
		if runtime.GOOS != "linux" {
			ginkgo.Skip("requires Linux Docker Compose")
		}
		project := "devsy-compose-" + random.String(12)
		ws := startLabelWorkspace(ctx, composeLabelFolder(project), project)
		filter := "label=com.docker.compose.project=" + project
		networks := func() string { return labelDocker(ctx, "network", "ls", "-q", "--filter", filter) }
		gomega.Expect(networks()).NotTo(gomega.BeEmpty())
		framework.ExpectNoError(ws.client.DevsyWorkspaceDelete(ctx, ws.name, "--force"))
		gomega.Expect(networks()).To(gomega.BeEmpty())
		ws.expectOnlyPeer(ctx)
	}, ginkgo.SpecTimeout(framework.TimeoutModerate()))
})

type labelWorkspace struct {
	client *framework.Framework
	name   string
	label  string
	peer   string
}

func newLabelWorkspace(name, label string) labelWorkspace {
	t := ginkgo.GinkgoT()
	t.Setenv(pkgconfig.EnvHome, t.TempDir())
	cwd, err := os.Getwd()
	framework.ExpectNoError(err)
	f, err := framework.SetupDockerProvider(filepath.Join(cwd, "bin"), "docker")
	framework.ExpectNoError(err)
	ws := labelWorkspace{client: f, name: name, label: label}
	ginkgo.DeferCleanup(func(ctx context.Context) {
		for _, id := range ws.containers(ctx) {
			labelDocker(ctx, "rm", "-fv", id)
		}
	})
	ginkgo.DeferCleanup(f.DevsyWorkspaceDelete, name, "--force")
	return ws
}

func startLabelWorkspace(ctx context.Context, folder, name string) labelWorkspace {
	ws := newLabelWorkspace(name, "devsy.down.test="+name)
	framework.ExpectNoError(
		ws.client.DevsyUp(ctx, folder, "--id", name, labelFlag, ws.label, noDaemonFlag),
	)
	ids := ws.containers(ctx)
	gomega.Expect(ids).To(gomega.HaveLen(1))
	expectLabelRunning(ctx, ids[0])
	ws.peer = labelDocker(
		ctx,
		"run",
		"-d",
		"--network=none",
		"--label",
		ws.label,
		labelTestImage,
		"sleep",
		"infinity",
	)
	gomega.Expect(ws.containers(ctx)).To(gomega.ConsistOf(ids[0], ws.peer))
	return ws
}

func (ws labelWorkspace) expectStatus(ctx context.Context, expected string) {
	status, err := ws.client.DevsyStatus(ctx, ws.name)
	framework.ExpectNoError(err)
	gomega.Expect(status.State).To(gomega.Equal(expected))
}

func (ws labelWorkspace) containers(ctx context.Context) []string {
	return strings.Fields(
		labelDocker(ctx, "ps", "-aq", "--no-trunc", "--filter", "label="+ws.label),
	)
}

func (ws labelWorkspace) expectOnlyPeer(ctx context.Context) {
	gomega.Expect(ws.containers(ctx)).To(gomega.ConsistOf(ws.peer))
	expectLabelRunning(ctx, ws.peer)
}

func expectLabelRunning(ctx context.Context, id string) {
	gomega.Expect(labelDocker(ctx, "inspect", "--format", "{{.State.Running}}", id)).
		To(gomega.Equal("true"))
}

func composeLabelFolder(project string) string {
	t := ginkgo.GinkgoT()
	t.Setenv("COMPOSE_PROJECT_NAME", project)
	dir := t.TempDir()
	composeFile := filepath.Join(dir, "compose.yaml")
	framework.ExpectNoError(os.WriteFile(composeFile, []byte(`services:
  app:
    image: `+labelTestImage+`
    working_dir: /workspace
    command: [sleep, infinity]
`), 0o600))
	framework.ExpectNoError(os.WriteFile(filepath.Join(dir, ".devcontainer.json"), []byte(`{
  "dockerComposeFile": "compose.yaml",
  "service": "app",
  "workspaceFolder": "/workspace",
  "updateRemoteUserUID": false
}`), 0o600))
	ginkgo.DeferCleanup(func(ctx context.Context) {
		labelDocker(
			ctx,
			"compose",
			"-p",
			project,
			"-f",
			composeFile,
			"down",
			"--volumes",
			"--timeout",
			"0",
		)
	})
	return dir
}

func labelDocker(ctx context.Context, args ...string) string {
	ginkgo.GinkgoHelper()
	var out bytes.Buffer
	helper := docker.DockerHelper{DockerCommand: "docker"}
	err := helper.Run(ctx, args, docker.Streams{Stdout: &out, Stderr: ginkgo.GinkgoWriter})
	framework.ExpectNoError(err, "docker %v", args)
	return strings.TrimSpace(out.String())
}
