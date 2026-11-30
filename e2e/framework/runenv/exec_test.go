package runenv

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/suite"
)

const (
	hiddenDriveEntry      = `=C:=C:\x`
	envDockerContextEmpty = "DOCKER_CONTEXT="
)

// TestHelperProcess is re-executed by ExecRunner tests; it is not a real test.
func TestHelperProcess(t *testing.T) {
	mode := os.Getenv("DEVSY_CI_HELPER")
	if mode == "" {
		t.Skip("helper process only")
	}
	if run, ok := helperModes()[mode]; ok {
		run()
	}
	os.Exit(0)
}

func helperModes() map[string]func() {
	return map[string]func(){
		"success": func() {
			_, _ = fmt.Fprint(os.Stdout, "stdout")
			_, _ = fmt.Fprint(os.Stderr, "stderr")
		},
		"exit3": func() {
			fmt.Fprint(os.Stderr, "bad things")
			os.Exit(3)
		},
		"output-sleep": func() {
			_, _ = fmt.Fprint(os.Stderr, "diagnostic")
			_, _ = fmt.Fprint(os.Stdout, "ready")
			time.Sleep(time.Minute)
		},
		"sleep": func() { time.Sleep(time.Minute) },
		"flood": floodStdout,
		"env":   func() { _, _ = os.Stdout.WriteString(os.Getenv("DEVSY_CI_VAR")) },
	}
}

func floodStdout() {
	chunk := strings.Repeat("x", 1024)
	for range 256 {
		_, _ = os.Stdout.WriteString(chunk)
	}
	_, _ = os.Stdout.WriteString("END")
}

type ExecSuite struct{ suite.Suite }

func TestExecSuite(t *testing.T) { suite.Run(t, new(ExecSuite)) }

func helperCommand(mode string, extraEnv ...string) Command {
	return Command{
		Path:    os.Args[0],
		Args:    []string{"-test.run=^TestHelperProcess$"},
		Env:     append([]string{"DEVSY_CI_HELPER=" + mode}, extraEnv...),
		Timeout: 30 * time.Second,
	}
}

func (s *ExecSuite) TestSuccessCapturesBothStreams() {
	var stdout, stderr bytes.Buffer
	cmd := helperCommand("success")
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	res, err := (ExecRunner{}).Run(context.Background(), cmd)
	s.Require().NoError(err)
	s.Zero(res.ExitCode)
	s.Equal("stdout", res.Stdout)
	s.Equal("stderr", res.Stderr)
	s.Equal(res.Stdout, stdout.String())
	s.Equal(res.Stderr, stderr.String())
	s.Zero(res.StdoutDropped)
	s.Zero(res.StderrDropped)
}

func (s *ExecSuite) TestExitCodeAndStderr() {
	res, err := ExecRunner{}.Run(context.Background(), helperCommand("exit3"))
	s.Require().NoError(err)
	s.Equal(3, res.ExitCode)
	s.Contains(res.Stderr, "bad things")
	s.False(res.TimedOut)
}

func (s *ExecSuite) TestTimeoutKillsChild() {
	cmd := helperCommand("sleep")
	cmd.Timeout = 300 * time.Millisecond
	start := time.Now()
	res, err := ExecRunner{}.Run(context.Background(), cmd)
	s.Require().NoError(err)
	s.True(res.TimedOut)
	s.Equal(-1, res.ExitCode)
	s.Less(time.Since(start), 20*time.Second)
}

func (s *ExecSuite) TestFullCaptureAndLiveTee() {
	var live bytes.Buffer
	cmd := helperCommand("flood")
	cmd.Stdout = &live
	res, err := ExecRunner{}.Run(context.Background(), cmd)
	s.Require().NoError(err)
	s.Zero(res.ExitCode)
	s.Equal(strings.Repeat("x", 256*1024)+"END", res.Stdout)
	s.True(strings.HasSuffix(res.Stdout, "END"))
	s.Equal(res.Stdout, live.String())
	s.Zero(res.StdoutDropped)
}

func (s *ExecSuite) TestEnvOverlayReplacesParent() {
	s.T().Setenv("DEVSY_CI_VAR", "parent")
	res, err := ExecRunner{}.Run(context.Background(), helperCommand("env", "DEVSY_CI_VAR=child"))
	s.Require().NoError(err)
	s.Equal("child", strings.TrimSpace(res.Stdout))
}

func (s *ExecSuite) TestStartFailureAndCancel() {
	_, err := ExecRunner{}.Run(context.Background(), Command{Path: "/definitely/not/here"})
	s.Require().Error(err)
	s.Contains(err.Error(), "/definitely/not/here")

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res, err := ExecRunner{}.Run(ctx, helperCommand("sleep"))
	s.Require().ErrorIs(err, context.Canceled)
	s.Equal(-1, res.ExitCode)

	_, err = ExecRunner{}.Run(context.Background(), Command{})
	s.Require().Error(err)
}

func (s *ExecSuite) TestOverlayEnv() {
	const (
		empty  = "EMPTY="
		newest = "PATH=/newer"
		home   = "HOME=/h"
	)
	base := []string{"PATH=/a", "Path=/b", home, hiddenDriveEntry, empty}
	overlay := []string{"PATH=/new", envDockerContextEmpty, newest}

	s.Equal(
		[]string{"Path=/b", home, hiddenDriveEntry, empty, envDockerContextEmpty, newest},
		overlayEnv(base, overlay, false),
		"case-sensitive keeps Path distinct",
	)
	s.Equal(
		[]string{home, hiddenDriveEntry, empty, envDockerContextEmpty, newest},
		overlayEnv(base, overlay, true),
		"Windows folds case and drops duplicates",
	)
	s.Equal(base, overlayEnv(base, nil, true))
}

func (s *ExecSuite) TestLookupEnv() {
	env := []string{"Path=C:\\a", "X=1", "X=2", "=C:=C:\\"}
	v, ok := LookupEnv(env, "PATH", true)
	s.True(ok)
	s.Equal("C:\\a", v)
	_, ok = LookupEnv(env, "PATH", false)
	s.False(ok)
	v, _ = LookupEnv(env, "X", false)
	s.Equal("2", v)
	v, ok = LookupEnv(env, "=C:", false)
	s.True(ok)
	s.Equal("C:\\", v)
}

func (s *ExecSuite) TestRedact() {
	fake := "ghs_" + "0123456789abcdefghijklmnopqrstuv"
	pat := "github_pat_" + "11ABCDEFG0123456789_abcdefghijk"
	key := "-----BEGIN OPENSSH " + "PRIVATE KEY-----\nb3BlbnNzaC1rZXk\nAAAA\n-----END OPENSSH PRIVATE KEY-----"
	for name, tc := range map[string]struct {
		in      string
		secrets []string
		gone    string
	}{
		"github token":      {"token " + fake + " end", nil, fake},
		"fine grained pat":  {"x " + pat, nil, pat},
		"bearer header":     {"Authorization: Bearer abc.def.ghi", nil, "abc.def.ghi"},
		"basic header":      {"authorization: basic dXNlcjpwYXNz", nil, "dXNlcjpwYXNz"},
		"env assignment":    {"GH_ACCESS_TOKEN=hunter22secret next", nil, "hunter22secret"},
		"quoted assignment": {`DB_PASSWORD="two words"`, nil, "two words"},
		"docker config":     {`{"auths":{"r":{"auth": "dXNlcjpwYXNz"}}}`, nil, "dXNlcjpwYXNz"},
		"url userinfo":      {"git clone https://bot:s3cr3tpass@host/x", nil, "s3cr3tpass"},
		"private key":       {"before\n" + key + "\nafter", nil, "b3BlbnNzaC1rZXk"},
		"unterminated key":  {"-----BEGIN RSA PRIVATE KEY-----\nMIIEow", nil, "MIIEow"},
		"exact secret":      {"value is opaque-value-123 here", []string{"opaque-value-123"}, "opaque-value-123"},
	} {
		s.Run(name, func() {
			got := Redact(tc.in, tc.secrets...)
			s.NotContains(got, tc.gone)
			s.Contains(got, redacted)
		})
	}
	s.Equal("plain output: 3 specs passed", Redact("plain output: 3 specs passed"))
	s.Equal("short x stays", Redact("short x stays", "x"), "tiny secrets ignored")
}

func (s *ExecSuite) TestRedactMasksFoldedHeaderAndKeepsExtraFilters() {
	input := "Authorization:\n Bearer primary-fixture\n  continuation-fixture\n" +
		"public detail\n" + `{"auth":"registry-fixture"}`
	got := Redact(input)
	s.NotContains(got, "primary-fixture")
	s.NotContains(got, "continuation-fixture")
	s.NotContains(got, "registry-fixture")
	s.Contains(got, "public detail")
	s.Contains(got, `{"auth":"`+redacted+`"}`)
}

type blockedWriter struct {
	entered chan struct{}
	release chan struct{}
}

func (w *blockedWriter) Write(p []byte) (int, error) {
	close(w.entered)
	<-w.release
	return len(p), nil
}

func (s *ExecSuite) TestBlockedLiveWriterCancellation() {
	w := &blockedWriter{entered: make(chan struct{}), release: make(chan struct{})}
	defer close(w.release)
	cmd := helperCommand("output-sleep")
	cmd.Stdout = w
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	type outcome struct {
		result CommandResult
		err    error
	}
	done := make(chan outcome, 1)
	go func() { result, err := (ExecRunner{}).Run(ctx, cmd); done <- outcome{result, err} }()
	select {
	case <-w.entered:
	case <-time.After(10 * time.Second):
		s.FailNow("writer not entered")
	}
	cancel()
	select {
	case got := <-done:
		s.ErrorIs(got.err, context.Canceled)
		s.Equal("ready", got.result.Stdout)
		s.Equal("diagnostic", got.result.Stderr)
	case <-time.After(10 * time.Second):
		s.FailNow("canceled command blocked")
	}
}
