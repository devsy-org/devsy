package build

import (
	"context"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("Docker prebuild selection", ginkgo.Label("build"), func() {
	ginkgo.It(
		"reuses a remote prebuild without resolving its tag twice",
		func(ctx context.Context) {
			framework.SkipUnlessOS("linux", "requires Docker on the same loopback interface")
			t := ginkgo.GinkgoT()
			t.Setenv("DEVSY_HOME", t.TempDir())
			t.Setenv("DEVSY_CONFIG", "")
			initial, err := os.Getwd()
			framework.ExpectNoError(err)
			folder := framework.CopyTestdata("tests/build/testdata/docker", initial)
			f, err := framework.SetupDockerProvider(filepath.Join(initial, "bin"), "docker")
			framework.ExpectNoError(err)
			backend := registry.New(registry.Logger(log.New(io.Discard, "", 0)))
			var reads atomic.Int32
			server := httptest.NewServer(
				http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Method == http.MethodGet &&
						strings.Contains(r.URL.Path, "/manifests/devsy-") {
						reads.Add(1)
					}
					backend.ServeHTTP(w, r)
				}),
			)
			defer server.Close()
			repo, err := name.NewRepository(
				server.Listener.Addr().String() + "/" + filepath.Base(folder),
			)
			framework.ExpectNoError(err)
			framework.ExpectNoError(f.DevsyBuild(ctx, folder, "--repository", repo.Name()))
			tags, err := remote.List(repo, remote.WithContext(ctx))
			framework.ExpectNoError(err)
			gomega.Expect(tags).To(gomega.HaveLen(1))
			ref := repo.Tag(tags[0]).Name()
			// #nosec G204 -- the reference belongs to the test's private loopback registry
			cmd := exec.CommandContext(ctx, "docker", "image", "rm", ref)
			output, err := cmd.CombinedOutput()
			gomega.Expect(err).NotTo(gomega.HaveOccurred(), "%s", output)
			reads.Store(0)
			_, stderr, err := f.ExecCommandCapture(ctx, []string{
				"workspace",
				"build",
				folder,
				"--repository",
				repo.Name(),
				"--no-build",
				"--skip-push",
				"--log-level=info",
			})
			framework.ExpectNoError(err)
			gomega.Expect(stderr).To(gomega.ContainSubstring("using prebuilt image " + ref))
			gomega.Expect(reads.Load()).To(gomega.Equal(int32(1)))
		},
		ginkgo.SpecTimeout(framework.TimeoutModerate()),
	)
})
