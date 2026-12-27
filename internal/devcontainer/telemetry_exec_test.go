package devcontainer

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"

	"al.essio.dev/pkg/shellescape"
	"github.com/devsy-org/devsy/internal/shell"
	pkgconfig "github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	stdioFlag    = "--stdio"
	plainCommand = "echo ok"
	// fakeAgentCommand stands in for the in-container CLI: it prints what its
	// environment says about telemetry.
	fakeAgentCommand = `devsy() { echo "dnt=${DO_NOT_TRACK-unset} ` +
		`disable=${DEVSY_DISABLE_TELEMETRY-unset} ` +
		`id=${DEVSY_TELEMETRY_DISTINCT_ID-unset}"; }; devsy internal agent container setup`
)

// containerEnvDriver runs an exec the way a container created before the host
// had an opt-out does: in a shell whose environment holds no telemetry
// variables.
type containerEnvDriver struct {
	driver.Driver
	ran []string
}

func (d *containerEnvDriver) CommandDevContainer(
	ctx context.Context,
	params *driver.CommandParams,
) error {
	d.ran = append(d.ran, params.Command)
	return shell.RunEmulatedShell(ctx, &shell.CommandRunner{
		Command: params.Command,
		Environ: []string{"PATH=" + os.Getenv("PATH")},
		Stdout:  params.Stdout,
		Stderr:  params.Stdout,
	})
}

func setHostOptOut(t *testing.T, disable, doNotTrack string) {
	t.Helper()
	t.Setenv(pkgconfig.EnvDisableTelemetry, disable)
	t.Setenv(pkgconfig.EnvDoNotTrack, doNotTrack)
}

func TestResumedContainerWithoutOptOutSeesTheHostOptOut(t *testing.T) {
	const quiet = "dnt=unset disable=unset id=unset\n"
	tests := map[string]struct {
		disable, doNotTrack, want string
	}{
		"host sets one":        {"", "1", "dnt=1 disable=unset id=unset\n"},
		"host sets upper true": {"", "TRUE", "dnt=1 disable=unset id=unset\n"},
		"host sets the flag":   {pkgconfig.BoolTrue, "", "dnt=unset disable=true id=unset\n"},
		"host sets both":       {pkgconfig.BoolTrue, "1", "dnt=1 disable=true id=unset\n"},
		"host sets nothing":    {"", "", quiet},
		"host sets zero":       {"", "0", quiet},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			setHostOptOut(t, tt.disable, tt.doNotTrack)
			r := &runner{driver: &containerEnvDriver{}, id: testRunnerID}
			var out bytes.Buffer
			require.NoError(t, r.Command(context.Background(), CommandParams{
				User: containerRootUser, Command: fakeAgentCommand, Stdout: &out,
			}))
			assert.Equal(t, tt.want, out.String())
		})
	}
}

func TestOptOutLeavesTheCommandAloneWithoutOne(t *testing.T) {
	setHostOptOut(t, "", "")
	d := &containerEnvDriver{}
	r := &runner{driver: d, id: testRunnerID}
	require.NoError(t, r.Command(context.Background(), CommandParams{Command: plainCommand}))
	assert.Equal(t, []string{plainCommand}, d.ran)
	assert.Equal(t, []string{"a", "b"}, withOptOutArgv([]string{"a", "b"}))
}

func TestArgvExecCarriesTheHostOptOut(t *testing.T) {
	setHostOptOut(t, pkgconfig.BoolTrue, "1")
	want := map[string]string{
		pkgconfig.EnvDoNotTrack:       "1",
		pkgconfig.EnvDisableTelemetry: pkgconfig.BoolTrue,
	}
	for name, value := range want {
		argv := withOptOutArgv([]string{"printenv", name})
		assert.Equal(t, "env", argv[0])
		var out bytes.Buffer
		require.NoError(t, shell.RunEmulatedShell(context.Background(), &shell.CommandRunner{
			Command: shellescape.QuoteCommand(argv),
			Environ: []string{"PATH=" + os.Getenv("PATH")},
			Stdout:  &out,
			Stderr:  &out,
		}))
		assert.Equal(t, value, strings.TrimSpace(out.String()), name)
	}
}

func TestSSHServerStartCarriesTheHostOptOut(t *testing.T) {
	setHostOptOut(t, "", "1")
	r := setupSSHArgvRunner(&mockDriver{})
	argv := r.buildSSHTunnelArgv()
	assert.Equal(
		t,
		[]string{"env", pkgconfig.EnvDoNotTrack + "=1", r.agentContainerPath()},
		argv[:3],
	)
	assert.Contains(t, argv, stdioFlag)
}
