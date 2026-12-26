package docker

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/devsy-org/devsy/internal/pool/provider/providertest"
	"github.com/devsy-org/devsy/internal/pool/session"
	"github.com/stretchr/testify/suite"
)

const execSleep = "sleep"

type RealExecSuite struct {
	suite.Suite
	h             *realDocker
	p             *Provider
	pool, id, uid string
}

func TestRealExecSuite(t *testing.T) { suite.Run(t, new(RealExecSuite)) }

func (s *RealExecSuite) SetupTest() {
	s.h = newRealDocker(s.T())
	s.p = newLocked(CLI{})
	s.pool = realPool(s.T())
	var err error
	s.id, err = session.NewID(s.pool)
	s.Require().NoError(err)
	s.uid = s.h.must(s.T(), nounContainer, verbCreate, "--name", resourcePrefix+s.id+"-workspace",
		"--label", provider.LabelPool+"="+s.pool, "--label", provider.LabelSession+"="+s.id,
		"--label", provider.LabelRole+"="+provider.RoleWorkspace,
		"--label", provider.LabelRoot+"="+testRootFor(s.pool),
		"-e", "KEEP=original", "-e", "REMOVE=original", "-e", "ALSO_REMOVE=original",
		"--network", "none", "--", providertest.Image, execSleep, "300")
	s.h.must(s.T(), nounContainer, verbStart, "--", s.uid)
}

func (s *RealExecSuite) TestExitOneIsACommandResult() {
	result := s.exec(provider.ExecRequest{Argv: []string{"sh", "-c", "exit 1"}})
	s.Equal(1, result.ExitCode)
}

func (s *RealExecSuite) TestStoppedContainerIsAnEngineError() {
	s.h.must(s.T(), nounContainer, "kill", "--", s.uid)
	result, err := (CLI{}).RunStream(
		s.T().Context(),
		s.uid,
		StreamRequest{Argv: []string{"/bin/false"}},
	)
	s.ErrorContains(err, "docker exec create")
	s.Zero(result.ExitCode)
	s.False(result.TimedOut)
}

func (s *RealExecSuite) TestMissingExecutableIsAnEngineError() {
	req := provider.ExecRequest{Argv: []string{"/no-such-executable"}}
	result, err := s.p.Exec(s.T().Context(), s.pool, s.id, req)
	s.Error(err)
	s.Zero(result.ExitCode)
}

func (s *RealExecSuite) TestExitCodeAndStreamTails() {
	result := s.exec(provider.ExecRequest{
		Argv:      []string{"sh", "-c", "printf oldout; printf olderr! >&2; exit 7"},
		MaxStdout: 3, MaxStderr: 4,
	})
	s.Equal(provider.ExecResult{
		ExitCode: 7, Stdout: []byte("out"), Stderr: []byte("err!"),
		StdoutTruncated: true, StderrTruncated: true,
	}, result)
}

func (s *RealExecSuite) TestTimeout() {
	runner := &timedExecRunner{}
	s.p = newLocked(runner)
	result := s.exec(provider.ExecRequest{
		Argv: []string{"sh", "-c", "printf started; sleep 20"}, Timeout: 3 * time.Second,
	})
	s.True(result.TimedOut)
	s.Equal("started", string(result.Stdout))
	s.T().Logf("timeout-to-return: %s", runner.overrun)
	s.Less(runner.overrun, 2*time.Second)
}

type timedExecRunner struct {
	CLI
	overrun time.Duration
}

func (r *timedExecRunner) RunStream(
	ctx context.Context, id string, req StreamRequest,
) (provider.ExecResult, error) {
	deadline, _ := ctx.Deadline()
	result, err := r.CLI.RunStream(ctx, id, req)
	r.overrun = time.Since(deadline)
	return result, err
}

func (s *RealExecSuite) TestLiteralArgvAndEnvOverrideAndUnset() {
	result := s.exec(provider.ExecRequest{
		Argv: []string{
			"sh", "-c", `printf '<%s>\n' "$@" "$KEEP" "${REMOVE-unset}" "${ALSO_REMOVE-unset}"`,
			"exec-test", spaced, shellBait, literalOption, "",
		},
		Env:   map[string]string{"KEEP": "new value", "REMOVE": "new value"},
		Unset: []string{"REMOVE", "ALSO_REMOVE"},
	})
	s.Zero(result.ExitCode, "%s", result.Stderr)
	want := "<a b>\n<$(id)>\n<" + literalOption + ">\n<>\n<new value>\n<unset>\n<unset>\n"
	s.Equal(want, string(result.Stdout))
	s.Empty(result.Stderr)
}

// A command that exits without reading its stdin can make the daemon reset the
// stream; the exit code must still come back.
func (s *RealExecSuite) TestUnreadStdinStillReportsTheExitCode() {
	stdin := bytes.Repeat([]byte("x"), provider.MaxExecStdin)
	for i := range 20 {
		result := s.exec(provider.ExecRequest{
			Argv: []string{"sh", "-c", "exit 3"}, Stdin: stdin,
		})
		s.Equal(3, result.ExitCode, "run %d", i)
	}
}

func (s *RealExecSuite) exec(req provider.ExecRequest) provider.ExecResult {
	s.T().Helper()
	result, err := s.p.Exec(s.T().Context(), s.pool, s.id, req)
	s.Require().NoError(err)
	return result
}
