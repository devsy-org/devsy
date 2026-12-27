//go:build windows

package clientimplementation

import (
	"io/fs"
	"os"
	"os/exec"
	"syscall"

	"github.com/devsy-org/devsy/internal/shell"
	"golang.org/x/sys/windows"
)

func (s *ProviderCommandErrorTestSuite) TestRealInvalidParameterStartFailureGetsHint() {
	self, err := os.Executable()
	s.Require().NoError(err)
	cmd := exec.Command(self)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.DETACHED_PROCESS | windows.CREATE_NEW_CONSOLE,
	}
	startErr := cmd.Start()
	s.Require().ErrorIs(startErr, windows.ERROR_INVALID_PARAMETER)

	err = providerLaunchError("lifecycle", startErr)

	s.ErrorIs(err, windows.ERROR_INVALID_PARAMETER)
	s.Contains(err.Error(), shell.InvalidProcessParameterHint)
	s.Contains(err.Error(), "The parameter is incorrect")
}

func (s *ProviderCommandErrorTestSuite) TestInvalidParameterFromOutputWriterGetsNoHint() {
	writeErr := &fs.PathError{Op: "write", Path: "stdout", Err: windows.ERROR_INVALID_PARAMETER}

	err := providerLaunchError("lifecycle", writeErr)

	s.ErrorIs(err, windows.ERROR_INVALID_PARAMETER)
	s.NotContains(err.Error(), shell.InvalidProcessParameterHint)
}
