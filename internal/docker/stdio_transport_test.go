package docker

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/devsy-org/devsy/internal/clierr"
	"github.com/devsy-org/devsy/pkg/log"
	dockerclient "github.com/docker/docker/client"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
	"go.uber.org/zap/zapcore"
)

const (
	outputFixtureEnv        = "DEVSY_DOCKER_EFFECTIVE_OUTPUT_TOKEN"
	stderrFixtureEnv        = "DEVSY_DOCKER_EFFECTIVE_STDERR_TOKEN"
	helperModeEnv           = "DEVSY_TEST_DIAL_STDIO_MODE"
	helperEchoMode          = "echo"
	helperHangMode          = "hang"
	helperStartFailureMode  = "command-failure"
	helperFailureCommandEnv = "DEVSY_TEST_DOCKER_FAILURE_COMMAND"
	helperDaemonFixtureEnv  = "DEVSY_DOCKER_TEST_DAEMON_TOKEN"
	helperExactFixtureEnv   = "DEVSY_DOCKER_TEST_EXACT_TOKEN"
	fixtureInfoCommand      = "info"
	fixtureStopCommand      = "stop"
	fixtureContainerName    = "fixture-container"
	startFoldedFixture      = "synthetic-docker-start-folded-value"
	startRegisteredFixture  = "synthetic-docker-start-registered-value"
	startPublicDetail       = "public Docker start detail"
	startInspectionDetail   = "public Docker inspection detail"
	shortShutdown           = 150 * time.Millisecond
	boundedInterval         = 5 * time.Second
	jsonFixtureMode         = "fail-json-stderr"
	mixedJSONFixtureMode    = "fail-mixed-json-stderr"
	jsonFixtureSizeEnv      = "DEVSY_DOCKER_JSON_FIXTURE_SIZE"
	bracketFixtureMode      = "fail-bracketed-stderr"
	utf8FixtureMode         = "fail-utf8-stderr"
	inspectFixture          = "fixture"
)

var helperModes = map[string]func(){
	helperEchoMode: func() { _, _ = io.Copy(os.Stdout, os.Stdin) },
	"fail": func() {
		_, _ = fmt.Fprintln(os.Stderr, "daemon unreachable")
		os.Exit(3)
	},
	"fail-secret": func() {
		_, _ = fmt.Fprintln(os.Stderr, "auth failed for hunter2-token")
		os.Exit(4)
	},
	"fail-effective-environment": func() {
		_, _ = fmt.Fprintln(os.Stdout, "public output", os.Getenv(outputFixtureEnv))
		_, _ = fmt.Fprintln(os.Stderr, "public diagnostic", os.Getenv(stderrFixtureEnv))
		os.Exit(23)
	},
	"fail-long-stderr": func() {
		value := os.Getenv(stderrFixtureEnv)
		_, _ = fmt.Fprint(os.Stderr, strings.Repeat("a", (32<<10)-len(value)+1), value)
		_, _ = fmt.Fprint(os.Stderr, strings.Repeat("b", 64<<10), "\npublic diagnostic tail\n")
		os.Exit(23)
	},
	jsonFixtureMode: func() {
		size, _ := strconv.Atoi(os.Getenv(jsonFixtureSizeEnv))
		encoder := json.NewEncoder(os.Stderr)
		encoder.SetIndent("", "  ")
		_ = encoder.Encode(map[string]string{
			"detail":  "public JSON diagnostic",
			"filler":  strings.Repeat("x", size),
			"message": os.Getenv(stderrFixtureEnv),
		})
		os.Exit(23)
	},
	mixedJSONFixtureMode: func() {
		_, _ = fmt.Fprintln(os.Stderr, "public Docker context")
		_ = json.NewEncoder(os.Stderr).Encode(map[string]string{
			"message": os.Getenv(stderrFixtureEnv),
		})
		os.Exit(23)
	},
	bracketFixtureMode: func() {
		size, _ := strconv.Atoi(os.Getenv(jsonFixtureSizeEnv))
		_, _ = fmt.Fprintln(os.Stderr, "[task] operation blocked\n[1/3] checking runtime")
		_, _ = fmt.Fprintln(os.Stderr, strings.Repeat("a", size))
		_, _ = fmt.Fprintln(os.Stderr, "public diagnostic tail")
		os.Exit(23)
	},
	utf8FixtureMode: func() {
		_, _ = fmt.Fprint(
			os.Stderr,
			strings.Repeat("a\n", (16<<10)-1),
			"a€\n",
			strings.Repeat("m\n", 16<<10),
			"€\n",
			strings.Repeat("b\n", (16<<10)-1),
		)
		os.Exit(23)
	},
	helperHangMode: func() { time.Sleep(time.Minute) },
	"lingering": func() {
		_ = os.Stdout.Close()
		time.Sleep(time.Minute)
	},
	"spawn-child": func() {
		spawnChild()
		time.Sleep(time.Minute)
	},
	"spawn-child-exit":     spawnChild,
	"daemon":               serveFakeDaemon,
	helperStartFailureMode: failDockerFixtureCommand,
}

func failDockerFixtureCommand() {
	if len(os.Args) <= 1 {
		return
	}
	command := os.Args[1]
	if command == "volume" && len(os.Args) > 2 {
		command += "/" + os.Args[2]
	}
	failure := os.Getenv(helperFailureCommandEnv)
	if command == failure {
		writeDockerFixtureFailure()
	}
	if failure == "start" && command == "inspect" {
		_, _ = fmt.Fprintln(os.Stdout, startInspectionDetail, startRegisteredFixture)
	}
	if command == "volume/list" {
		_, _ = fmt.Fprintln(os.Stdout, "fixture-volume-entry")
	}
}

func writeDockerFixtureFailure() {
	if exact := os.Getenv(helperExactFixtureEnv); exact != "" {
		_, _ = fmt.Fprint(os.Stderr, exact)
		os.Exit(23)
	}
	if daemon := os.Getenv(helperDaemonFixtureEnv); daemon != "" {
		_, _ = fmt.Fprintln(os.Stderr, daemon)
	}
	_, _ = fmt.Fprint(
		os.Stderr,
		"Authorization:\n Bearer "+startFoldedFixture+" cannot connect\n\n"+startPublicDetail+" "+startRegisteredFixture,
	)
	os.Exit(23)
}

func TestMain(m *testing.M) {
	mode := os.Getenv(helperModeEnv)
	if mode == "" {
		os.Exit(m.Run())
	}
	if run, ok := helperModes[mode]; ok {
		run()
	}
	os.Exit(0)
}

func TestDockerMasksReturnedFailureOutput(t *testing.T) {
	executable, err := os.Executable()
	require.NoError(t, err)
	for _, tc := range []struct {
		command string
		run     func(*DockerHelper, context.Context, string) error
	}{
		{"start", (*DockerHelper).StartContainer},
		{fixtureStopCommand, (*DockerHelper).Stop},
		{"rm", (*DockerHelper).Remove},
		{"unpause", (*DockerHelper).UnpauseContainer},
		{"volume/list", (*DockerHelper).DeleteVolume},
		{"volume/rm", (*DockerHelper).DeleteVolume},
		{fixtureInfoCommand, func(helper *DockerHelper, ctx context.Context, _ string) error { return helper.Ping(ctx) }},
		{"machine", func(helper *DockerHelper, ctx context.Context, _ string) error {
			return helper.StartPodmanMachine(ctx)
		}},
	} {
		t.Run(tc.command, func(t *testing.T) {
			helper := &DockerHelper{
				DockerCommand: executable,
				Environment: []string{
					helperModeEnv + "=" + helperStartFailureMode,
					helperFailureCommandEnv + "=" + tc.command,
					"DEVSY_DOCKER_TEST_TOKEN=" + startRegisteredFixture,
				},
			}
			err := tc.run(helper, t.Context(), fixtureContainerName)
			assertDockerReturnedDiagnostic(t, err)
			if tc.command == fixtureInfoCommand {
				err = helper.CheckRuntimeHealth(t.Context())
				require.ErrorIs(t, err, ErrRuntimeUnavailable)
				require.NotContains(t, err.Error(), startFoldedFixture)
			}
		})
	}
}

func TestDockerCapturedFailureMasksBeforeTrimming(t *testing.T) {
	const fixture = " synthetic-trim-canary "
	executable, err := os.Executable()
	require.NoError(t, err)
	for _, tc := range []struct {
		command string
		run     func(*DockerHelper, context.Context) error
	}{
		{fixtureInfoCommand, (*DockerHelper).Ping},
		{fixtureStopCommand, func(helper *DockerHelper, ctx context.Context) error {
			return helper.Stop(ctx, fixtureContainerName)
		}},
	} {
		t.Run(tc.command, func(t *testing.T) {
			helper := &DockerHelper{
				DockerCommand: executable,
				Environment: []string{
					helperModeEnv + "=" + helperStartFailureMode,
					helperFailureCommandEnv + "=" + tc.command,
					helperExactFixtureEnv + "=" + fixture,
				},
			}
			err := tc.run(helper, t.Context())
			require.Error(t, err)
			require.NotContains(t, err.Error(), strings.TrimSpace(fixture))
			require.Contains(t, err.Error(), "***")
		})
	}
}

func TestDockerCapturedFailurePreservesDaemonClassification(t *testing.T) {
	const fixture = "cannot connect to the docker daemon"
	executable, err := os.Executable()
	require.NoError(t, err)
	for _, tc := range []struct {
		command string
		run     func(*DockerHelper) error
	}{
		{fixtureInfoCommand, func(helper *DockerHelper) error { return helper.Ping(t.Context()) }},
		{fixtureStopCommand, func(helper *DockerHelper) error { return helper.Stop(t.Context(), fixtureContainerName) }},
	} {
		t.Run(tc.command, func(t *testing.T) {
			helper := &DockerHelper{
				DockerCommand: executable,
				Environment: []string{
					helperModeEnv + "=" + helperStartFailureMode,
					helperFailureCommandEnv + "=" + tc.command,
					helperDaemonFixtureEnv + "=" + fixture,
				},
			}
			err := tc.run(helper)
			require.Error(t, err)
			require.NotContains(t, err.Error(), fixture)
			require.Contains(t, err.Error(), "***")
			require.NotContains(t, err.Error(), startPublicDetail)
			require.Equal(
				t,
				clierr.CodeDockerDaemonUnreachable,
				clierr.Classify(fmt.Errorf("preflight: %w", err)).Code,
			)
			var exit *exec.ExitError
			require.ErrorAs(t, err, &exit)
			require.Equal(t, 23, exit.ExitCode())
		})
	}
}

func TestDockerCapturedFailureMasksEscapedJSONValues(t *testing.T) {
	const value = `synthetic"combined-json-value`
	executable, err := os.Executable()
	require.NoError(t, err)
	helper := &DockerHelper{
		DockerCommand: executable,
		Environment: []string{
			helperModeEnv + "=" + mixedJSONFixtureMode,
			stderrFixtureEnv + "=" + value,
		},
	}
	err = helper.Stop(t.Context(), fixtureContainerName)
	var exit *exec.ExitError
	require.ErrorAs(t, err, &exit)
	require.Equal(t, 23, exit.ExitCode())
	require.ErrorContains(t, err, "public Docker context")
	require.NotContains(t, err.Error(), "combined-json-value")
	require.ErrorContains(t, err, `"message":"***"`)
}

func TestDockerStartMasksSupplementalDiagnostics(t *testing.T) {
	executable, err := os.Executable()
	require.NoError(t, err)
	observed := log.InitTestObserved(t, zapcore.DebugLevel)
	helper := &DockerHelper{
		DockerCommand: executable,
		Environment: []string{
			helperModeEnv + "=" + helperStartFailureMode,
			helperFailureCommandEnv + "=start",
			"DEVSY_DOCKER_TEST_TOKEN=" + startRegisteredFixture,
		},
	}
	require.Error(t, helper.StartContainer(t.Context(), fixtureContainerName))
	require.Positive(t, observed.FilterMessageSnippet(startInspectionDetail).Len())
	require.Zero(t, observed.FilterMessageSnippet(startRegisteredFixture).Len())
}

func TestDockerInspectMasksEffectiveEnvironment(t *testing.T) {
	const privateOutput = "synthetic-docker-output-value"
	const privateDiagnostic = "synthetic-docker-diagnostic-value"
	executable, err := os.Executable()
	require.NoError(t, err)
	helper := &DockerHelper{
		DockerCommand: executable,
		Environment: []string{
			helperModeEnv + "=fail-effective-environment",
			outputFixtureEnv + "=" + privateOutput,
			stderrFixtureEnv + "=" + privateDiagnostic,
		},
	}
	err = helper.Inspect(t.Context(), []string{inspectFixture}, "image", &[]map[string]any{})
	require.Error(t, err)
	var exit *exec.ExitError
	require.ErrorAs(t, err, &exit)
	require.Equal(t, 23, exit.ExitCode())
	for _, text := range []string{"public output", "public diagnostic"} {
		require.ErrorContains(t, err, text)
	}
	for _, text := range []string{privateOutput, privateDiagnostic} {
		require.NotContains(t, err.Error(), text)
	}
}

func assertDockerReturnedDiagnostic(t *testing.T, err error) {
	t.Helper()
	var exitErr *exec.ExitError
	require.ErrorAs(t, err, &exitErr)
	require.Equal(t, 23, exitErr.ExitCode())
	require.Contains(t, err.Error(), "***")
	require.NotContains(t, err.Error(), startPublicDetail)
	require.NotContains(t, err.Error(), startFoldedFixture)
	require.NotContains(t, err.Error(), startRegisteredFixture)
}

func TestDockerInspectMasksBeforeBoundingStderr(t *testing.T) {
	const value = "synthetic-stderr-boundary-value"
	executable, err := os.Executable()
	require.NoError(t, err)
	helper := &DockerHelper{
		DockerCommand: executable,
		Environment: []string{
			helperModeEnv + "=fail-long-stderr",
			stderrFixtureEnv + "=" + value,
		},
	}
	err = helper.Inspect(t.Context(), []string{inspectFixture}, "image", &[]map[string]any{})
	require.Error(t, err)
	var exit *exec.ExitError
	require.ErrorAs(t, err, &exit)
	require.Equal(t, 23, exit.ExitCode())
	message := err.Error()
	require.False(
		t,
		strings.Contains(message, "synthetic-stderr-boundary"),
		"partial value reached the display",
	)
	require.Contains(t, message, "[command diagnostic omitted: size limit]")
	require.Less(t, len(message), 66<<10)
}

func TestDockerInspectMasksPrettyJSONStderr(t *testing.T) {
	const value = `synthetic"pretty-json-value`
	executable, err := os.Executable()
	require.NoError(t, err)
	for _, tc := range []struct {
		name string
		size int
	}{
		{"complete", 0},
		{"oversized", 96 << 10},
	} {
		t.Run(tc.name, func(t *testing.T) {
			helper := &DockerHelper{
				DockerCommand: executable,
				Environment: []string{
					helperModeEnv + "=" + jsonFixtureMode,
					jsonFixtureSizeEnv + "=" + strconv.Itoa(tc.size),
					stderrFixtureEnv + "=" + value,
				},
			}
			err := helper.Inspect(
				t.Context(),
				[]string{inspectFixture},
				"image",
				&[]map[string]any{},
			)
			require.Error(t, err)
			message := err.Error()
			require.False(
				t,
				strings.Contains(message, "pretty-json-value"),
				"escaped value reached the display",
			)
			if tc.size == 0 {
				require.Contains(t, message, "***")
				require.Contains(t, message, "public JSON diagnostic")
			} else {
				require.Contains(t, message, "[command diagnostic omitted: size limit]")
			}
		})
	}
}

func TestDockerInspectKeepsBracketedDiagnostics(t *testing.T) {
	executable, err := os.Executable()
	require.NoError(t, err)
	for _, size := range []int{0, 96 << 10} {
		t.Run(strconv.Itoa(size), func(t *testing.T) {
			helper := &DockerHelper{
				DockerCommand: executable,
				Environment: []string{
					helperModeEnv + "=" + bracketFixtureMode,
					jsonFixtureSizeEnv + "=" + strconv.Itoa(size),
					"DEVSY_DOCKER_MULTILINE_TOKEN=first-line\nsecond-line",
				},
			}
			err := helper.Inspect(
				t.Context(),
				[]string{inspectFixture},
				"image",
				&[]map[string]any{},
			)
			require.Error(t, err)
			for _, detail := range []string{"[task] operation blocked", "[1/3] checking runtime", "public diagnostic tail"} {
				require.True(t, strings.Contains(err.Error(), detail), "missing detail %q", detail)
			}
		})
	}
}

func TestDockerInspectKeepsBoundedDiagnosticUTF8(t *testing.T) {
	executable, err := os.Executable()
	require.NoError(t, err)
	helper := &DockerHelper{
		DockerCommand: executable,
		Environment:   []string{helperModeEnv + "=" + utf8FixtureMode},
	}
	err = helper.Inspect(t.Context(), []string{inspectFixture}, "image", &[]map[string]any{})
	var exit *exec.ExitError
	require.ErrorAs(t, err, &exit)
	require.Equal(t, 23, exit.ExitCode())
	require.False(t, utf8.Valid(exit.Stderr), "raw capture keeps its byte boundaries")
	require.True(t, utf8.ValidString(err.Error()), "display contains an incomplete rune")
	require.ErrorContains(t, err, "omitting ")
	require.ErrorContains(t, err, strings.Repeat("b\n", 8))
	require.ErrorContains(t, err, exit.Error())
	require.LessOrEqual(t, len(err.Error()), 64<<10)
}

// spawnChild starts a long-lived descendant immediately and reports its pid,
// standing in for docker starting SSH before it exits or waits.
func spawnChild() {
	exe, err := os.Executable()
	if err != nil {
		os.Exit(2)
	}
	//nolint:gosec // re-executes this test binary
	cmd := exec.Command(exe)
	cmd.Env = append(envWithout(os.Environ(), helperModeEnv), helperModeEnv+"=hang")
	if err := cmd.Start(); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "start descendant:", err)
		os.Exit(2)
	}
	_, _ = fmt.Fprintf(os.Stdout, "%d\n", cmd.Process.Pid)
}

func envWithout(environ []string, key string) []string {
	prefix := strings.ToUpper(key) + "="
	kept := make([]string, 0, len(environ))
	for _, kv := range environ {
		if !strings.HasPrefix(strings.ToUpper(kv), prefix) {
			kept = append(kept, kv)
		}
	}
	return kept
}

func serveFakeDaemon() {
	reader := bufio.NewReader(os.Stdin)
	for {
		req, err := http.ReadRequest(reader)
		if err != nil {
			return
		}
		switch {
		case strings.HasSuffix(req.URL.Path, "/stuck"):
			time.Sleep(time.Minute)
			return
		case strings.HasSuffix(req.URL.Path, "/session"):
			_, _ = io.WriteString(
				os.Stdout,
				"HTTP/1.1 101 UPGRADED\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n",
			)
			_, _ = io.Copy(os.Stdout, reader)
			return
		}

		body := "OK"
		header := "Content-Type: text/plain\r\n"
		if strings.HasSuffix(req.URL.Path, "/info") {
			data, _ := json.Marshal(map[string]string{"Name": os.Getenv("DOCKER_HOST")})
			body = string(data)
			header = "Content-Type: application/json\r\n"
		}
		_, _ = fmt.Fprintf(
			os.Stdout,
			"HTTP/1.1 200 OK\r\nApi-Version: 1.41\r\n%sContent-Length: %d\r\n\r\n",
			header, len(body),
		)
		if req.Method != http.MethodHead {
			_, _ = io.WriteString(os.Stdout, body)
		}
	}
}

type StdioTransportSuite struct {
	suite.Suite
}

func TestStdioTransportSuite(t *testing.T) {
	suite.Run(t, new(StdioTransportSuite))
}

func helperInvocation(t *testing.T, mode string, extra ...string) *DockerInvocation {
	t.Helper()
	exe, err := os.Executable()
	require.NoError(t, err)
	env := map[string]string{helperModeEnv: mode}
	for _, kv := range extra {
		k, v, _ := strings.Cut(kv, "=")
		env[k] = v
	}
	return &DockerInvocation{DockerCmd: exe, env: env}
}

func dial(s *StdioTransportSuite, mode string, extra ...string) (*StdioTransport, *stdioConn) {
	transport := NewStdioTransport(helperInvocation(s.T(), mode, extra...))
	transport.ShutdownTimeout = shortShutdown
	conn, err := transport.Dial(context.Background())
	s.Require().NoError(err)
	s.T().Cleanup(func() { _ = conn.Close() })
	return transport, conn.(*stdioConn)
}

func assertTimeout(s *StdioTransportSuite, err error) {
	s.Require().Error(err)
	s.ErrorIs(err, os.ErrDeadlineExceeded)
	var netErr net.Error
	s.Require().ErrorAs(err, &netErr)
	s.True(netErr.Timeout())
}

func openConns(t *StdioTransport) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.conns)
}

func (s *StdioTransportSuite) TestRoundTripAndHalfClose() {
	_, conn := dial(s, "echo")

	_, err := conn.Write([]byte("ping"))
	s.Require().NoError(err)
	buf := make([]byte, 4)
	_, err = io.ReadFull(conn, buf)
	s.Require().NoError(err)
	s.Equal("ping", string(buf))

	s.Require().NoError(conn.CloseWrite())
	_, err = conn.Read(buf)
	s.ErrorIs(err, io.EOF, "echo exits cleanly once stdin is closed")
}

func (s *StdioTransportSuite) TestCloseWriteStillDrainsFinalResponse() {
	_, conn := dial(s, "echo")

	_, err := conn.Write([]byte("last words"))
	s.Require().NoError(err)
	s.Require().NoError(conn.CloseWrite())

	got, err := io.ReadAll(conn)
	s.Require().NoError(err)
	s.Equal("last words", string(got))

	_, err = conn.Write([]byte("more"))
	s.Error(err, "write after CloseWrite must fail")
}

func (s *StdioTransportSuite) TestStreamsMoreThanOnePipeBuffer() {
	_, conn := dial(s, "echo")
	payload := bytes.Repeat([]byte("0123456789abcdef"), 1<<18) // 4 MiB

	var wg sync.WaitGroup
	wg.Add(1)
	var writeErr error
	go func() {
		defer wg.Done()
		_, writeErr = conn.Write(payload)
		_ = conn.CloseWrite()
	}()
	got, err := io.ReadAll(conn)
	wg.Wait()

	s.Require().NoError(writeErr)
	s.Require().NoError(err)
	s.True(bytes.Equal(payload, got))
}

func (s *StdioTransportSuite) TestReadDeadlineExpiresAndCanBeReset() {
	_, conn := dial(s, "echo")

	s.Require().NoError(conn.SetReadDeadline(time.Now().Add(50 * time.Millisecond)))
	_, err := conn.Read(make([]byte, 1))
	assertTimeout(s, err)

	s.Require().NoError(conn.SetReadDeadline(time.Time{}))
	_, err = conn.Write([]byte("x"))
	s.Require().NoError(err)
	buf := make([]byte, 1)
	_, err = io.ReadFull(conn, buf)
	s.Require().NoError(err, "a zero time clears the deadline")
}

func (s *StdioTransportSuite) TestWriteDeadlineExpiresWhenChildStopsReading() {
	_, conn := dial(s, "hang")

	s.Require().NoError(conn.SetWriteDeadline(time.Now().Add(100 * time.Millisecond)))
	_, err := conn.Write(bytes.Repeat([]byte("x"), 16<<20))
	assertTimeout(s, err)
}

func (s *StdioTransportSuite) TestCombinedDeadlineCoversBothDirections() {
	_, conn := dial(s, "hang")
	s.Require().NoError(conn.SetDeadline(time.Now().Add(100 * time.Millisecond)))

	_, err := conn.Read(make([]byte, 1))
	assertTimeout(s, err)
	_, err = conn.Write(bytes.Repeat([]byte("x"), 16<<20))
	assertTimeout(s, err)
}

func (s *StdioTransportSuite) TestReadAndWriteDeadlinesAreIndependent() {
	_, conn := dial(s, "echo")
	s.Require().NoError(conn.SetReadDeadline(time.Now().Add(-time.Second)))

	_, err := conn.Write([]byte("still writable"))
	s.Require().NoError(err)
	_, err = conn.Read(make([]byte, 1))
	assertTimeout(s, err)
}

func (s *StdioTransportSuite) TestCloseUnblocksBlockedReadAndWrite() {
	_, conn := dial(s, "hang")

	readDone := make(chan error, 1)
	writeDone := make(chan error, 1)
	go func() {
		_, err := conn.Read(make([]byte, 1))
		readDone <- err
	}()
	go func() {
		_, err := conn.Write(bytes.Repeat([]byte("x"), 16<<20))
		writeDone <- err
	}()
	time.Sleep(100 * time.Millisecond)

	s.Require().NoError(conn.Close())
	for _, done := range []chan error{readDone, writeDone} {
		select {
		case err := <-done:
			s.Require().Error(err)
		case <-time.After(boundedInterval):
			s.Fail("blocked I/O was not released by Close")
		}
	}
	s.Require().NoError(conn.Close(), "Close is idempotent")
}

func (s *StdioTransportSuite) TestConcurrentCloseIsSafe() {
	_, conn := dial(s, "echo")

	var wg sync.WaitGroup
	for range 8 {
		wg.Add(3)
		go func() { defer wg.Done(); _ = conn.Close() }()
		go func() { defer wg.Done(); _ = conn.CloseWrite() }()
		go func() { defer wg.Done(); _, _ = conn.Read(make([]byte, 1)) }()
	}
	wg.Wait()
}

func (s *StdioTransportSuite) TestStdoutEOFFromLiveChildCannotBlockRead() {
	transport, conn := dial(s, "lingering")

	start := time.Now()
	_, err := conn.Read(make([]byte, 1))
	s.Require().Error(err)
	s.Less(time.Since(start), boundedInterval)

	s.Require().NoError(conn.Close())
	select {
	case <-conn.exited:
	default:
		s.Fail("child was not reaped after forced teardown")
	}
	s.Zero(openConns(transport))
}

func (s *StdioTransportSuite) TestSubprocessFailureSurfacesStderr() {
	_, conn := dial(s, "fail")

	_, err := conn.Read(make([]byte, 1))
	s.Require().Error(err)
	s.Contains(err.Error(), "daemon unreachable")
	s.Contains(err.Error(), "exit status 3")
}

func (s *StdioTransportSuite) TestCloseReleasesStderrPipe() {
	for _, mode := range []string{helperEchoMode, "fail", helperHangMode} {
		s.Run(mode, func() {
			_, conn := dial(s, mode)
			if mode == helperEchoMode {
				s.Require().NoError(conn.CloseWrite())
			}
			if mode != helperHangMode {
				_, _ = io.ReadAll(conn)
			}
			start := time.Now()
			s.Require().NoError(conn.Close())
			s.Less(
				time.Since(start),
				boundedInterval,
				"Close must not wait for the child's normal exit",
			)
			for name, stream := range map[string]io.Closer{
				"stdin": conn.stdin, "stdout": conn.stdout, "stderr": conn.stderr,
			} {
				file, ok := stream.(*os.File)
				s.Require().True(ok)
				s.ErrorIs(
					file.Close(),
					os.ErrClosed,
					"%s must be closed before Close returns",
					name,
				)
			}
		})
	}
}

func (s *StdioTransportSuite) TestStderrTailIsRedacted() {
	_, conn := dial(s, "fail-secret", "DOCKER_PASSWORD=hunter2-token")

	_, err := conn.Read(make([]byte, 1))
	s.Require().Error(err)
	s.Contains(err.Error(), "auth failed")
	s.NotContains(err.Error(), "hunter2-token")
}

func (s *StdioTransportSuite) TestStderrRedactsOverlappingSecretsLongestFirst() {
	conn := &stdioConn{redact: []string{"hunter2", "hunter2-token"}}
	s.Equal("*** ***", conn.redactSecrets("hunter2-token hunter2"))
}

func (s *StdioTransportSuite) TestStderrRedactsShortCredentials() {
	//nolint:gosec // Synthetic URL credentials exercise stderr redaction.
	invocation := &DockerInvocation{env: map[string]string{
		"DOCKER_PASSWORD": "x",
		"HTTPS_PROXY":     "http://user:p@proxy",
	}}
	conn := &stdioConn{redact: invocation.secretValues()}
	s.Equal("*** ***", conn.redactSecrets("x p"))
}

func (s *StdioTransportSuite) TestStderrDoesNotRedactReplacementMarker() {
	conn := &stdioConn{redact: []string{"hunter2-token", "*", "*"}}
	s.Equal("***", conn.redactSecrets("hunter2-token"))
}

func (s *StdioTransportSuite) TestMissingCommandIsActionable() {
	_, err := NewStdioTransport(&DockerInvocation{
		DockerCmd: "devsy-no-such-docker-binary",
		env:       map[string]string{},
	}).Dial(context.Background())
	s.Require().Error(err)
	s.Contains(err.Error(), "devsy-no-such-docker-binary")
}

func (s *StdioTransportSuite) TestCancelledContextDoesNotStartProcess() {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	transport := NewStdioTransport(helperInvocation(s.T(), "echo"))
	_, err := transport.Dial(ctx)
	s.ErrorIs(err, context.Canceled)
	s.Zero(openConns(transport))
}

func (s *StdioTransportSuite) TestCloseKillsUnresponsiveSubprocess() {
	transport, conn := dial(s, "hang")

	start := time.Now()
	s.Require().NoError(conn.Close())
	s.Less(time.Since(start), boundedInterval)
	s.Require().NoError(conn.Close(), "Close is idempotent")
	s.Zero(openConns(transport))
}

func (s *StdioTransportSuite) TestRepeatedDialsDoNotLeakGoroutines() {
	transport := NewStdioTransport(helperInvocation(s.T(), "echo"))
	transport.ShutdownTimeout = shortShutdown
	baseline := runtime.NumGoroutine()

	for range 20 {
		conn, err := transport.Dial(context.Background())
		s.Require().NoError(err)
		_, err = conn.Write([]byte("x"))
		s.Require().NoError(err)
		s.Require().NoError(conn.Close())
	}

	s.Eventually(func() bool {
		return runtime.NumGoroutine() <= baseline+2
	}, boundedInterval, 25*time.Millisecond, "goroutines accumulated across dials")
	s.Zero(openConns(transport))
}

func (s *StdioTransportSuite) TestDialedConnOutlivesDialContext() {
	ctx, cancel := context.WithCancel(context.Background())
	conn, err := NewStdioTransport(helperInvocation(s.T(), "echo")).Dial(ctx)
	s.Require().NoError(err)
	defer func() { _ = conn.Close() }()
	cancel()

	_, err = conn.Write([]byte("x"))
	s.Require().NoError(err)
	buf := make([]byte, 1)
	_, err = io.ReadFull(conn, buf)
	s.Require().NoError(err)
}

func (s *StdioTransportSuite) TestTransportCloseReleasesOwnedConnections() {
	transport, conn := dial(s, "echo")

	s.Require().NoError(transport.Close())
	_, err := conn.Read(make([]byte, 1))
	s.Error(err)
	s.Zero(openConns(transport))
}

func newDaemonClient(s *StdioTransportSuite) *Client {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	client, err := NewClientWithInvocation(
		ctx,
		helperInvocation(s.T(), "daemon", "DOCKER_HOST=ssh://provider-host"),
	)
	s.Require().NoError(err)
	client.stdio.ShutdownTimeout = shortShutdown
	s.T().Cleanup(func() { _ = client.Close() })
	return client
}

func (s *StdioTransportSuite) TestClientPingsAndUsesInvocationEnv() {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	client := newDaemonClient(s)

	_, err := client.Ping(ctx)
	s.Require().NoError(err)

	info, err := client.Info(ctx)
	s.Require().NoError(err)
	s.Equal("ssh://provider-host", info.Name)
}

func (s *StdioTransportSuite) TestClientHonorsInvocationAPIVersion() {
	const processPin = "1.39"
	for _, testCase := range []struct {
		name, processVersion, providerVersion, want string
		overrideProvider                            bool
	}{
		{name: "process pin", processVersion: processPin, want: processPin},
		{name: "provider pin", processVersion: processPin, providerVersion: "1.40", want: "1.40", overrideProvider: true},
		{name: "provider clears pin", processVersion: processPin, want: "1.41", overrideProvider: true},
		{name: "no pin negotiates", want: "1.41"},
	} {
		s.Run(testCase.name, func() {
			s.T().Setenv(dockerclient.EnvOverrideAPIVersion, testCase.processVersion)
			exe, err := os.Executable()
			s.Require().NoError(err)
			env := []string{helperModeEnv + "=daemon"}
			if testCase.overrideProvider {
				env = append(env, dockerclient.EnvOverrideAPIVersion+"="+testCase.providerVersion)
			}
			invocation, err := NewDockerInvocation(
				&DockerHelper{DockerCommand: exe, Environment: env},
			)
			s.Require().NoError(err)
			s.T().Setenv(dockerclient.EnvOverrideAPIVersion, "1.38")

			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			client, err := NewClientWithInvocation(ctx, invocation)
			s.Require().NoError(err)
			defer func() { s.NoError(client.Close()) }()
			s.Equal(testCase.want, client.ClientVersion())
		})
	}
}

func (s *StdioTransportSuite) TestClientRejectsEmptyInvocation() {
	_, err := NewClientWithInvocation(context.Background(), &DockerInvocation{})
	s.Error(err)
}

func echoThrough(s *StdioTransportSuite, conn net.Conn, msg string) {
	_, err := conn.Write([]byte(msg))
	s.Require().NoError(err)
	buf := make([]byte, len(msg))
	_, err = io.ReadFull(conn, buf)
	s.Require().NoError(err)
	s.Equal(msg, string(buf))
}

func (s *StdioTransportSuite) TestCancelledUpgradeReturnsPromptlyWithoutDisturbingOthers() {
	client := newDaemonClient(s)

	healthy, err := client.DialHijack(context.Background(), "/session", "tcp", nil)
	s.Require().NoError(err)
	defer func() { _ = healthy.Close() }()
	echoThrough(s, healthy, "before")
	baseline := openConns(client.stdio)

	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(200*time.Millisecond, cancel)
	start := time.Now()
	_, err = client.DialHijack(ctx, "/stuck", "tcp", nil)
	s.Require().Error(err)
	s.ErrorIs(err, context.Canceled)
	s.Less(time.Since(start), boundedInterval)

	echoThrough(s, healthy, "after")
	s.Eventually(func() bool { return openConns(client.stdio) == baseline },
		boundedInterval, 25*time.Millisecond, "aborted attempt's child must be cleaned up")
}

func (s *StdioTransportSuite) TestCancelBeforeUpgradeStartsDoesNotSpawn() {
	client := newDaemonClient(s)
	before := openConns(client.stdio)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := client.DialHijack(ctx, "/session", "tcp", nil)
	s.ErrorIs(err, context.Canceled)
	s.Equal(before, openConns(client.stdio))
}

func (s *StdioTransportSuite) TestCancelAfterSuccessfulUpgradeKeepsConnection() {
	client := newDaemonClient(s)

	ctx, cancel := context.WithCancel(context.Background())
	conn, err := client.DialHijack(ctx, "/session", "tcp", nil)
	s.Require().NoError(err)
	defer func() { _ = conn.Close() }()

	cancel()
	time.Sleep(100 * time.Millisecond)
	echoThrough(s, conn, "still alive")
}

func (s *StdioTransportSuite) TestClientCloseReleasesHijackedConnections() {
	client := newDaemonClient(s)

	conn, err := client.DialHijack(context.Background(), "/session", "tcp", nil)
	s.Require().NoError(err)
	echoThrough(s, conn, "hi")

	s.Require().NoError(client.Close())
	_, err = conn.Read(make([]byte, 1))
	s.Require().Error(err)
	s.Zero(openConns(client.stdio))
}
