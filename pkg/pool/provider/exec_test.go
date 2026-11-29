package provider

import (
	"testing"
	"time"

	"github.com/stretchr/testify/suite"
)

type ExecLimitsSuite struct{ suite.Suite }

func TestExecLimitsSuite(t *testing.T) { suite.Run(t, new(ExecLimitsSuite)) }

func (s *ExecLimitsSuite) TestPathOverrideNeedsNoUnset() {
	argv := []string{"true"}
	unset := []string{"VAR"}
	path := map[string]string{"PATH": "/nonexistent"}
	s.NoError(CheckExec(ExecRequest{Argv: argv, Env: path}))
	s.NoError(CheckExec(ExecRequest{Argv: argv, Unset: unset}))
	s.NoError(CheckExec(ExecRequest{
		Argv: argv, Env: map[string]string{"Path": "x"}, Unset: unset,
	}))
	s.ErrorIs(CheckExec(ExecRequest{Argv: argv, Env: path, Unset: unset}), ErrInvalidExec)
}

func (s *ExecLimitsSuite) TestTimeout() {
	s.Equal(30*time.Second, ClampExecTimeout(0))
	s.Equal(30*time.Second, ClampExecTimeout(-time.Second))
	s.Equal(time.Second, ClampExecTimeout(time.Second))
	s.Equal(time.Hour, ClampExecTimeout(2*time.Hour))
}

func (s *ExecLimitsSuite) TestOutputCap() {
	s.Equal(64<<10, ClampExecOutputCap(0))
	s.Equal(64<<10, ClampExecOutputCap(-1))
	s.Equal(1, ClampExecOutputCap(1))
	s.Equal(1<<20, ClampExecOutputCap(2<<20))
}
