//go:build unix

package tunnel

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/devsy-org/devsy/pkg/log"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap/zapcore"
)

const (
	updateConfigRecordEnv     = "UPDATE_CONFIG_RECORD"
	updateConfigSubcommand    = "internal agent workspace update-config"
	updateConfigWorkspaceInfo = "info $(false) 'quoted' ;\\ `echo x` end"
)

type updateConfigClient struct {
	localHostTunnelClient
	infoErr   error
	infoCalls int
}

func (c *updateConfigClient) AgentInfo(
	opts provider.CLIOptions,
) (string, *provider.AgentWorkspaceInfo, error) {
	c.infoCalls++
	if c.infoErr != nil && c.infoCalls == 1 {
		return "", nil, c.infoErr
	}
	return c.localHostTunnelClient.AgentInfo(opts)
}

type updateConfigCase struct {
	name         string
	plan         []bool
	infoErr      error
	dataPath     string
	failCommand  bool
	wantRuns     int
	wantInfo     int
	wantAgentDir bool
	wantLog      string
}

func TestUpdateConfigIterations(t *testing.T) {
	for _, tc := range []updateConfigCase{
		{
			name:    "refresh failure skips the agent lookup and the command",
			plan:    []bool{false},
			wantLog: "Error refreshing workspace options: refresh failed",
		},
		{
			name:     "agent info failure skips only that iteration",
			plan:     []bool{true, true},
			infoErr:  errors.New("no info"),
			wantRuns: 1,
			wantInfo: 2,
			wantLog:  "Error compressing workspace info: no info",
		},
		{
			name:     "empty agent data path omits the agent dir flag",
			plan:     []bool{true},
			wantRuns: 1,
			wantInfo: 1,
		},
		{
			name:         "agent data path adds the agent dir flag",
			plan:         []bool{true},
			dataPath:     "data $HOME 'q' \"x\" ;end",
			wantRuns:     1,
			wantInfo:     1,
			wantAgentDir: true,
		},
		{
			name:     "refresh failure does not stop later iterations",
			plan:     []bool{false, true},
			wantRuns: 1,
			wantInfo: 1,
			wantLog:  "Error refreshing workspace options: refresh failed",
		},
		{
			name:        "command failure logs the output and keeps looping",
			plan:        []bool{true, true},
			failCommand: true,
			wantRuns:    2,
			wantInfo:    2,
			wantLog:     "Error updating remote workspace: boom",
		},
	} {
		t.Run(tc.name, func(t *testing.T) { assertUpdateConfigCase(t, tc) })
	}
}

func assertUpdateConfigCase(t *testing.T, tc updateConfigCase) {
	t.Helper()
	logs := log.InitTestObserved(t, zapcore.ErrorLevel)
	dir := t.TempDir()
	path := filepath.Join(dir, "agent")
	record := filepath.Join(dir, "runs")
	t.Setenv(updateConfigRecordEnv, record)
	script := "#!/bin/sh\nprintf '%s\\000' \"$0\" \"$@\" >> \"$" + updateConfigRecordEnv + "\"\n" +
		"printf '\\n' >> \"$" + updateConfigRecordEnv + "\"\n"
	if tc.failCommand {
		script += "echo boom >&2\nexit 1\n"
	}
	root := writeHostAgent(t, path, script)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	workspace := &updateConfigClient{
		localHostTunnelClient: localHostTunnelClient{
			path: path, info: updateConfigWorkspaceInfo, dataPath: tc.dataPath,
		},
		infoErr: tc.infoErr,
	}
	calls := 0
	workspace.refresh = func(context.Context) error {
		step := calls
		calls++
		if step >= len(tc.plan) {
			cancel()
			return ctx.Err()
		}
		if !tc.plan[step] {
			return errors.New("refresh failed")
		}
		return nil
	}
	tunnel := NewContainerTunnel(workspace)
	tunnel.updateConfigInterval = time.Millisecond
	tunnel.updateConfig(ctx, localHostShellSSH(t))

	runs := readUpdateConfigRuns(t, root)
	require.Len(t, runs, tc.wantRuns)
	require.Equal(t, tc.wantInfo, workspace.infoCalls)
	for _, run := range runs {
		require.Equal(t, updateConfigArgs(path, tc), run)
	}
	if tc.wantLog != "" {
		require.GreaterOrEqual(t, logs.FilterMessageSnippet(tc.wantLog).Len(), 1)
	}
}

// updateConfigArgs is the literal argument vector the agent must receive,
// whatever the shell would otherwise do with the values.
func updateConfigArgs(agentPath string, tc updateConfigCase) string {
	args := append([]string{agentPath}, strings.Fields(updateConfigSubcommand)...)
	args = append(args, "--workspace-info", updateConfigWorkspaceInfo)
	if tc.wantAgentDir {
		args = append(args, "--agent-dir", tc.dataPath)
	}
	return strings.Join(args, "\x00") + "\x00"
}

func readUpdateConfigRuns(t *testing.T, root *os.Root) []string {
	t.Helper()
	data, err := root.ReadFile("runs")
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	require.NoError(t, err)
	return strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
}

func TestUpdateConfigStopsOnContextCancellation(t *testing.T) {
	for _, cancelBeforeStart := range []bool{true, false} {
		name := "during a wait"
		if cancelBeforeStart {
			name = "before the first wait"
		}
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) { assertUpdateConfigStops(t, cancelBeforeStart) })
		})
	}
}

func assertUpdateConfigStops(t *testing.T, cancelBeforeStart bool) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	refreshed := 0
	workspace := &updateConfigClient{localHostTunnelClient: localHostTunnelClient{
		refresh: func(context.Context) error { refreshed++; return nil },
	}}
	tunnel := NewContainerTunnel(workspace)
	tunnel.updateConfigInterval = time.Hour
	if cancelBeforeStart {
		cancel()
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		tunnel.updateConfig(ctx, nil)
	}()
	synctest.Wait()
	if !cancelBeforeStart {
		select {
		case <-done:
			t.Fatal("updateConfig returned before cancellation")
		default:
		}
		cancel()
		synctest.Wait()
	}
	select {
	case <-done:
	default:
		t.Fatal("updateConfig did not stop after cancellation")
	}
	require.Zero(t, refreshed)
	require.Zero(t, workspace.infoCalls)
}
