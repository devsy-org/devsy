//go:build !windows

package docker

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	hostdocker "github.com/devsy-org/devsy/internal/docker"
)

const stubPermissionDenied = "permission denied"

const dialStdioResetText = "error while Copy (stream to stdout): read unix @->/var/run/docker.sock: " +
	"read: connection reset by peer"

// stubDialStdio is a docker executable whose dial-stdio emits wire, writes
// stderr and exits 1, like the CLI does when the daemon resets the stream.
func stubDialStdio(s *ProviderSuite, wire []byte, stderr string) *hostdocker.StdioTransport {
	s.T().Helper()
	var octal strings.Builder
	for _, b := range wire {
		fmt.Fprintf(&octal, "\\%03o", b)
	}
	script := fmt.Sprintf("#!/bin/sh\nprintf '%s'\necho '%s' >&2\nexit 1\n", octal.String(), stderr)
	path := filepath.Join(s.T().TempDir(), "docker")
	s.Require().NoError(os.WriteFile(path, []byte(script), 0o600))
	s.chmodTestDir(path, 0o700)
	invocation, err := hostdocker.NewDockerInvocation(&hostdocker.DockerHelper{DockerCommand: path})
	s.Require().NoError(err)
	return hostdocker.NewStdioTransport(invocation)
}

func (s *ProviderSuite) TestExecStreamResetThroughStdioHelper() {
	frame := testExecFrame(1, "body")
	for _, tc := range []struct {
		name   string
		wire   []byte
		stderr string
		fails  bool
	}{
		{name: "between frames", wire: frame, stderr: dialStdioResetText},
		{
			name: "after stderr frame", wire: append(testExecFrame(2, "e"), frame...),
			stderr: dialStdioResetText,
		},
		{
			name: "inside header", wire: append(append([]byte{}, frame...), frame[:3]...),
			stderr: dialStdioResetText, fails: true,
		},
		{
			name: "inside payload", wire: frame[:len(frame)-1], stderr: dialStdioResetText,
			fails: true,
		},
		{name: "other helper failure", wire: frame, stderr: stubPermissionDenied, fails: true},
		{
			name: "reset on the stdin side", wire: frame,
			stderr: strings.Replace(dialStdioResetText, "stdout", "stdin", 1), fails: true,
		},
	} {
		s.Run(tc.name, func() {
			transport := stubDialStdio(s, tc.wire, tc.stderr)
			defer func() { _ = transport.Close() }()
			conn, err := transport.Dial(s.T().Context())
			s.Require().NoError(err)
			var out, errOut strings.Builder
			err = copyExecFrames(conn, &out, &errOut)
			if tc.fails {
				s.Error(err)
				return
			}
			s.Require().NoError(err)
			s.Contains(out.String(), "body")
		})
	}
}

// The transport redacts credential values from the stderr it exposes. A value
// that equals a word of the reset message must not hide the cause.
func (s *ProviderSuite) TestExecStreamResetSurvivesRedaction() {
	s.T().Setenv("POOL_TEST_TOKEN", "peer")
	transport := stubDialStdio(s, testExecFrame(1, "body"), dialStdioResetText)
	defer func() { _ = transport.Close() }()
	conn, err := transport.Dial(s.T().Context())
	s.Require().NoError(err)
	var out, errOut strings.Builder
	s.Require().NoError(copyExecFrames(conn, &out, &errOut))
	s.Equal("body", out.String())
}
