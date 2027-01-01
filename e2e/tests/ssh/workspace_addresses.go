package ssh

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/devsy-org/devsy/internal/workspaceaddress"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

const (
	formatJSON       = "json"
	cmdAddresses     = "addresses"
	flagResultFormat = "--result-format"
)

type reply struct {
	status int
	body   string
}

var _ = ginkgo.Describe("devsy workspace addresses",
	ginkgo.Label("workspace-addresses"), func() {
		ginkgo.It(
			"serves two copies of a project at their own names until stop or delete",
			ginkgo.SpecTimeout(framework.TimeoutModerate()),
			func(ctx context.Context) {
				framework.SkipOnWindows("skipping on windows")
				initialDir, err := os.Getwd()
				framework.ExpectNoError(err)

				f := framework.NewDefaultFramework(initialDir + "/bin")
				_ = f.DevsyProviderAdd(ctx, "docker")
				framework.ExpectNoError(f.DevsyProviderUse(ctx, "docker"))

				var names []string
				for range 2 {
					dir := framework.CopyTestdataNoChdir(
						filepath.Join(
							initialDir,
							"tests",
							"ssh",
							"testdata",
							"workspace-addresses",
						),
					)
					ginkgo.DeferCleanup(func(cleanupCtx context.Context) {
						_ = f.DevsyWorkspaceDelete(cleanupCtx, dir)
					})
					framework.ExpectNoError(f.DevsyUp(ctx, dir))
					names = append(names, filepath.Base(dir))
				}

				first := workspaceAddress(ctx, f, names[0])
				second := workspaceAddress(ctx, f, names[1])
				firstBody := expectApp(ctx, first.URL)
				gomega.Expect(expectApp(ctx, second.URL)).NotTo(gomega.Equal(firstBody))
				gomega.Expect(expectApp(ctx, first.FallbackURL)).To(gomega.Equal(firstBody))
				gomega.Expect(statusFor(ctx, first.URL, "evil.example")).
					To(gomega.Equal(http.StatusMisdirectedRequest))

				framework.ExpectNoError(f.DevsyStop(ctx, names[0]))
				gomega.Expect(statusFor(ctx, second.URL, hostOf(first.URL))).
					To(gomega.Equal(http.StatusMisdirectedRequest))
				gomega.Expect(listAddresses(ctx, f)).
					To(gomega.HaveLen(1))

				framework.ExpectNoError(f.DevsyWorkspaceDelete(ctx, names[1]))
				gomega.Expect(listAddresses(ctx, f)).To(gomega.BeEmpty())
			},
		)
	})

func listAddresses(ctx context.Context, f *framework.Framework) []workspaceaddress.Address {
	out, err := f.ExecCommandOutput(ctx,
		[]string{cmdWorkspace, cmdAddresses, flagResultFormat, formatJSON})
	framework.ExpectNoError(err)
	var addresses []workspaceaddress.Address
	framework.ExpectNoError(json.Unmarshal([]byte(out), &addresses))
	return addresses
}

func workspaceAddress(
	ctx context.Context,
	f *framework.Framework,
	workspaceName string,
) workspaceaddress.Address {
	for _, address := range listAddresses(ctx, f) {
		if address.Workspace == strings.ToLower(workspaceName) {
			return address
		}
	}
	ginkgo.Fail("no address for workspace " + workspaceName)
	return workspaceaddress.Address{}
}

func hostOf(address string) string {
	parsed, err := url.Parse(address)
	framework.ExpectNoError(err)
	return parsed.Host
}

func request(ctx context.Context, address, host string) (reply, error) {
	parsed, err := url.Parse(address)
	if err != nil {
		return reply{}, err
	}
	get, err := http.NewRequestWithContext(ctx, http.MethodGet,
		"http://127.0.0.1:"+parsed.Port(), http.NoBody)
	if err != nil {
		return reply{}, err
	}
	get.Host = host
	response, err := http.DefaultClient.Do(get)
	if err != nil {
		return reply{}, err
	}
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(response.Body)
	return reply{status: response.StatusCode, body: string(body)}, err
}

func statusFor(ctx context.Context, address, host string) int {
	received, err := request(ctx, address, host)
	framework.ExpectNoError(err)
	return received.status
}

func expectApp(ctx context.Context, address string) string {
	var body string
	gomega.Eventually(ctx, func() (int, error) {
		received, err := request(ctx, address, hostOf(address))
		body = received.body
		return received.status, err
	}, 60*time.Second, 2*time.Second).Should(gomega.Equal(http.StatusOK))
	return body
}
