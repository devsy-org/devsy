package runusercommands

import (
	"context"
	"os"
	"path/filepath"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("managed setup overrides", ginkgo.Label(replayCommand), func() {
	ginkgo.It("resolves only the file override and keeps CLI assignments literal",
		ginkgo.SpecTimeout(framework.TimeoutModerate()), verifyManagedOverride)
})

func verifyManagedOverride(ctx context.Context) {
	const remoteEnvFlag = "--remote-env"
	ginkgo.GinkgoT().Setenv("REPLAY_REMOVED", "host")
	cwd, err := os.Getwd()
	framework.ExpectNoError(err)
	folder, f, err := framework.SetupDockerWorkspace("tests/runusercommands/testdata/override", cwd)
	framework.ExpectNoError(err)
	framework.ExpectNoError(f.DevsyUp(ctx, folder, "--wait-for", "postCreateCommand"))
	replay := []string{internalCommand, replayCommand, workspaceFolderFlag, folder}
	file := []string{"--override-config", filepath.Join(folder, "extra.json")}
	for _, tc := range []struct {
		flags []string
		want  string
	}{
		{file, "from:left=right||fallback|unset"},
		{append(file, remoteEnvFlag, "CHOICE=${containerEnv:SOURCE}"), "${containerEnv:SOURCE}||fallback|unset"},
		{[]string{remoteEnvFlag, "REPLAY_REMOVED="}, "saved|saved|saved|"},
		{[]string{remoteEnvFlag, "REPLAY_REMOVED=a=b"}, "saved|saved|saved|a=b"},
		{nil, "saved|saved|saved|unset"},
	} {
		_, stderr, err := f.ExecCommandCapture(ctx, append(replay, tc.flags...))
		framework.ExpectNoError(err, stderr)
		out, stderr, err := f.ExecCommandCapture(ctx, []string{
			workspaceCommand,
			execCommand,
			workspaceFolderFlag,
			folder,
			"--",
			catCommand,
			"/tmp/override-result",
		})
		framework.ExpectNoError(err, stderr)
		gomega.Expect(out).To(gomega.Equal(tc.want))
	}
}
