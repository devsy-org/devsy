package docker

import (
	"bufio"
	"bytes"
	"io"
	"net"
	"slices"
	"strings"
	"syscall"

	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/docker/docker/api/types"
	"github.com/docker/docker/pkg/stdcopy"
)

func (s *ProviderSuite) TestExecStreamDecodesFrames() {
	for _, tc := range []struct {
		name string
		wire []byte
		want provider.ExecResult
	}{
		{name: "empty"},
		{
			name: "complete",
			wire: testExecFrame(1, "whole"),
			want: provider.ExecResult{Stdout: []byte("whole")},
		},
		{
			name: "stdin follows stdout",
			wire: testExecFrame(0, "input"),
			want: provider.ExecResult{Stdout: []byte("input")},
		},
		{
			name: "interleaved",
			wire: slices.Concat(testExecFrame(1, "a"), testExecFrame(2, "b"),
				testExecFrame(1, "c"), testExecFrame(2, "d")),
			want: provider.ExecResult{Stdout: []byte("ac"), Stderr: []byte("bd")},
		},
		{
			name: "large",
			wire: testExecFrame(2, strings.Repeat("x", 64<<10)+"tail"),
			want: provider.ExecResult{Stderr: []byte("xtail"), StderrTruncated: true},
		},
	} {
		s.Run(tc.name, func() {
			result, err := s.decodeExecFrames(tc.wire)
			s.Require().NoError(err)
			s.Equal(tc.want, result)
		})
	}
}

func (s *ProviderSuite) TestExecStreamRejectsTruncatedFrames() {
	frame := testExecFrame(1, "body")
	for name, cut := range map[string]int{"short header": 7, "short payload": len(frame) - 1} {
		s.Run(name, func() {
			wire := slices.Concat(frame, frame[:cut])
			_, err := s.decodeExecFrames(wire)
			s.ErrorIs(err, io.ErrUnexpectedEOF)
			s.ErrorContains(err, "docker exec stream")
		})
	}
}

func (s *ProviderSuite) TestExecStreamRejectsUnknownFrameType() {
	_, err := s.decodeExecFrames(testExecFrame(42, "body"))
	s.ErrorContains(err, "docker exec stream: unexpected Docker exec stream type 42")
}

func (s *ProviderSuite) TestExecStreamResetEndsOnlyBetweenFrames() {
	frame := testExecFrame(1, "body")
	for _, tc := range []struct {
		name string
		wire []byte
		want error
	}{
		{name: "between frames", wire: frame},
		{name: "inside header", wire: slices.Concat(frame, frame[:3]), want: syscall.ECONNRESET},
		{name: "inside payload", wire: frame[:len(frame)-1], want: syscall.ECONNRESET},
	} {
		s.Run(tc.name, func() {
			conn, peer := net.Pipe()
			defer func() { _ = peer.Close() }()
			reader := io.MultiReader(bytes.NewReader(tc.wire), errReader{syscall.ECONNRESET})
			attached := types.HijackedResponse{Conn: conn, Reader: bufio.NewReader(reader)}
			result, err := readExecOutput(s.T().Context(), attached, StreamRequest{})
			if tc.want == nil {
				s.Require().NoError(err)
				s.Equal("body", string(result.Stdout))
				return
			}
			s.ErrorIs(err, tc.want)
		})
	}
}

type errReader struct{ err error }

func (r errReader) Read([]byte) (int, error) { return 0, r.err }

func (s *ProviderSuite) decodeExecFrames(wire []byte) (provider.ExecResult, error) {
	s.T().Helper()
	conn, peer := net.Pipe()
	defer func() { _ = peer.Close() }()
	attached := types.HijackedResponse{Conn: conn, Reader: bufio.NewReader(bytes.NewReader(wire))}
	return readExecOutput(s.T().Context(), attached, StreamRequest{MaxStdout: 5, MaxStderr: 5})
}

func testExecFrame(kind byte, data string) []byte {
	var wire bytes.Buffer
	_, _ = stdcopy.NewStdWriter(&wire, stdcopy.StdType(kind)).Write([]byte(data))
	return wire.Bytes()
}

func (s *ProviderSuite) TestStreamTailHandlesExactFillWrapAndLargeWrites() {
	out := tailBuffer{limit: 5}
	for _, step := range []struct {
		write, tail string
		truncated   bool
	}{
		{"ab", "ab", false},
		{"cde", "abcde", false},
		{"fg", "cdefg", true},
		{"hijk", "ghijk", true},
		{"lmnopqr", "nopqr", true},
		{"st", "pqrst", true},
	} {
		n, err := out.Write([]byte(step.write))
		s.Require().NoError(err)
		s.Equal(len(step.write), n)
		s.Equal(step.tail, string(out.bytes()))
		s.Equal(step.truncated, out.truncated)
	}
}
