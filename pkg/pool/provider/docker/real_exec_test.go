package docker

import (
	"testing"
	"time"

	"github.com/devsy-org/devsy/pkg/pool/provider"
	"github.com/devsy-org/devsy/pkg/pool/provider/providertest"
	"github.com/devsy-org/devsy/pkg/pool/session"
	"github.com/stretchr/testify/suite"
)

const execSleep = "sleep"

type RealExecSuite struct {
	suite.Suite
	p        *Provider
	pool, id string
}

func TestRealExecSuite(t *testing.T) { suite.Run(t, new(RealExecSuite)) }

func (s *RealExecSuite) SetupTest() {
	h := newRealDocker(s.T())
	s.p = newLocked(CLI{})
	s.pool = realPool(s.T())
	var err error
	s.id, err = session.NewID(s.pool)
	s.Require().NoError(err)
	uid := h.must(s.T(), nounContainer, verbCreate, "--name", resourcePrefix+s.id+"-workspace",
		"--label", provider.LabelPool+"="+s.pool, "--label", provider.LabelSession+"="+s.id,
		"--label", provider.LabelRole+"="+provider.RoleWorkspace,
		"--label", provider.LabelRoot+"="+testRootFor(s.pool),
		"-e", "KEEP=original", "-e", "REMOVE=original", "-e", "ALSO_REMOVE=original",
		"--network", "none", "--", providertest.Image, execSleep, "300")
	h.must(s.T(), nounContainer, verbStart, "--", uid)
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
	start := time.Now()
	result := s.exec(provider.ExecRequest{
		Argv: []string{execSleep, "20"}, Timeout: 250 * time.Millisecond,
	})
	s.True(result.TimedOut)
	s.Less(time.Since(start), 10*time.Second)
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

func (s *RealExecSuite) exec(req provider.ExecRequest) provider.ExecResult {
	s.T().Helper()
	result, err := s.p.Exec(s.T().Context(), s.pool, s.id, req)
	s.Require().NoError(err)
	return result
}
