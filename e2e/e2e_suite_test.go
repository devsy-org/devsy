package e2e

// Blank imports register the e2e test suites.
import (
	"context"
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/devsy-org/devsy/cmd"
	"github.com/devsy-org/devsy/e2e/framework"
	_ "github.com/devsy-org/devsy/e2e/tests/activity"
	_ "github.com/devsy-org/devsy/e2e/tests/build"
	_ "github.com/devsy-org/devsy/e2e/tests/ci"
	_ "github.com/devsy-org/devsy/e2e/tests/configapply"
	_ "github.com/devsy-org/devsy/e2e/tests/configread"
	_ "github.com/devsy-org/devsy/e2e/tests/context"
	_ "github.com/devsy-org/devsy/e2e/tests/delivery"
	_ "github.com/devsy-org/devsy/e2e/tests/dockerbuildkit"
	_ "github.com/devsy-org/devsy/e2e/tests/dockercontext"
	_ "github.com/devsy-org/devsy/e2e/tests/dockerinstall"
	_ "github.com/devsy-org/devsy/e2e/tests/down"
	_ "github.com/devsy-org/devsy/e2e/tests/exec"
	_ "github.com/devsy-org/devsy/e2e/tests/extends"
	_ "github.com/devsy-org/devsy/e2e/tests/extends-up"
	_ "github.com/devsy-org/devsy/e2e/tests/feature"
	_ "github.com/devsy-org/devsy/e2e/tests/goal"
	_ "github.com/devsy-org/devsy/e2e/tests/ide"
	_ "github.com/devsy-org/devsy/e2e/tests/integration"
	_ "github.com/devsy-org/devsy/e2e/tests/isolation"
	_ "github.com/devsy-org/devsy/e2e/tests/land"
	_ "github.com/devsy-org/devsy/e2e/tests/limit"
	_ "github.com/devsy-org/devsy/e2e/tests/logs"
	_ "github.com/devsy-org/devsy/e2e/tests/machine"
	_ "github.com/devsy-org/devsy/e2e/tests/machineprovider"
	_ "github.com/devsy-org/devsy/e2e/tests/mcp"
	_ "github.com/devsy-org/devsy/e2e/tests/outdated"
	_ "github.com/devsy-org/devsy/e2e/tests/provider"
	_ "github.com/devsy-org/devsy/e2e/tests/rename"
	_ "github.com/devsy-org/devsy/e2e/tests/runusercommands"
	_ "github.com/devsy-org/devsy/e2e/tests/self"
	_ "github.com/devsy-org/devsy/e2e/tests/snapshot"
	_ "github.com/devsy-org/devsy/e2e/tests/ssh"
	_ "github.com/devsy-org/devsy/e2e/tests/template"
	_ "github.com/devsy-org/devsy/e2e/tests/toolcontract"
	_ "github.com/devsy-org/devsy/e2e/tests/tunnel"
	_ "github.com/devsy-org/devsy/e2e/tests/up"
	_ "github.com/devsy-org/devsy/e2e/tests/up-features"
	_ "github.com/devsy-org/devsy/e2e/tests/upgrade"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	"k8s.io/apimachinery/pkg/util/wait"
)

func TestMain(m *testing.M) {
	// The external runtime self-execs this test binary as the real supervisor.
	if len(os.Args) > 2 && os.Args[1] == "internal" && os.Args[2] == "runtime-supervisor" {
		cmd.Execute()
		return
	}
	if handled, code := dispatchFixtureCredentialHelper(); handled {
		os.Exit(code)
	}
	os.Exit(m.Run())
}

// TestRunE2ETests checks configuration parameters (specified through flags) and then runs
// E2E tests using the Ginkgo runner.
// If a "report directory" is specified, one or more JUnit test reports will be
// generated in this directory, and cluster logs will also be saved.
// This function is called on each Ginkgo node in parallel mode.
func TestRunE2ETests(t *testing.T) {
	if runtime.GOOS != "linux" {
		go framework.ServeAgent()

		// wait for http server to be up and running (max 30s)
		err := wait.PollUntilContextTimeout(
			context.Background(), time.Second, 30*time.Second, true,
			func(context.Context) (bool, error) {
				return os.Getenv("DEVSY_AGENT_URL") != "", nil
			},
		)
		if err != nil {
			t.Fatal("timeout waiting for DEVSY_AGENT_URL to be set after 30s")
		}
	}
	gomega.RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "Devsy e2e suite")
}
