package provider

import (
	"testing"
	"time"

	"github.com/stretchr/testify/suite"
)

type ExecLimitsSuite struct{ suite.Suite }

func TestExecLimitsSuite(t *testing.T) { suite.Run(t, new(ExecLimitsSuite)) }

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
