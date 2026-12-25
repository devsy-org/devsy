package docker

import (
	"bufio"
	"errors"
	"io"
	"os"
	"strings"
)

const missingDevUserMsg = `user "dev" not found in passwd`

type passwdRewriteCase struct {
	name    string
	input   string
	want    string
	wantUID string
	wantGID string
	wantErr string
}

func (s *DockerDriverTestSuite) openColonFiles(input string) (*os.File, *os.File) {
	dir := s.T().TempDir()

	in, err := os.CreateTemp(dir, "in")
	s.Require().NoError(err)
	s.T().Cleanup(func() { _ = in.Close() })
	_, err = in.WriteString(input)
	s.Require().NoError(err)
	_, err = in.Seek(0, io.SeekStart)
	s.Require().NoError(err)

	out, err := os.CreateTemp(dir, "out")
	s.Require().NoError(err)
	s.T().Cleanup(func() { _ = out.Close() })

	return in, out
}

func (s *DockerDriverTestSuite) readColonOutput(out *os.File) string {
	_, err := out.Seek(0, io.SeekStart)
	s.Require().NoError(err)
	data, err := io.ReadAll(out)
	s.Require().NoError(err)
	return string(data)
}

func passwdRewriteCases() []passwdRewriteCase {
	const (
		root   = "root:x:0:0:root:/root:/bin/bash"
		daemon = "daemon:x:1:1:daemon:/usr/sbin:/usr/sbin/nologin"
	)

	return []passwdRewriteCase{
		{
			name:    "rewrites only the target user",
			input:   root + "\n" + "dev:x:1001:1002:Dev User:/home/dev:/bin/zsh\n" + daemon + "\n",
			want:    root + "\n" + "dev:x:1000:1000:Dev User:/home/dev:/bin/zsh\n" + daemon + "\n",
			wantUID: "1001",
			wantGID: "1002",
		},
		{
			name:    "copies comments and short lines unchanged",
			input:   "# comment\ndev:x:1001\n\n" + "dev:x:1001:1002:Dev:/home/dev:/bin/sh\n",
			want:    "# comment\ndev:x:1001\n\n" + "dev:x:1000:1000:Dev:/home/dev:/bin/sh\n",
			wantUID: "1001",
			wantGID: "1002",
		},
		{
			name:    "keeps colons inside the last field",
			input:   "dev:x:1001:1002:Dev:/home/dev:/bin/sh:extra\n",
			want:    "dev:x:1000:1000:Dev:/home/dev:/bin/sh:extra\n",
			wantUID: "1001",
			wantGID: "1002",
		},
		{
			name:    "adds a missing trailing newline",
			input:   "dev:x:1001:1002:Dev:/home/dev:/bin/sh",
			want:    "dev:x:1000:1000:Dev:/home/dev:/bin/sh\n",
			wantUID: "1001",
			wantGID: "1002",
		},
		{
			name:    "rewrites duplicates and reports the last one",
			input:   "dev:x:1001:1002:A:/home/a:/bin/sh\n" + "dev:x:2001:2002:B:/home/b:/bin/sh\n",
			want:    "dev:x:1000:1000:A:/home/a:/bin/sh\n" + "dev:x:1000:1000:B:/home/b:/bin/sh\n",
			wantUID: "2001",
			wantGID: "2002",
		},
		{
			name:    "does not match a user by prefix",
			input:   "developer:x:1001:1002:Dev:/home/d:/bin/sh\n" + "dev:x:1003:1004:Dev:/home/dev:/bin/sh\n",
			want:    "developer:x:1001:1002:Dev:/home/d:/bin/sh\n" + "dev:x:1000:1000:Dev:/home/dev:/bin/sh\n",
			wantUID: "1003",
			wantGID: "1004",
		},
	}
}

func passwdMissingUserCases() []passwdRewriteCase {
	const root = "root:x:0:0:root:/root:/bin/bash"

	return []passwdRewriteCase{
		{
			name:    "fails when the user is missing and still copies lines",
			input:   root + "\n",
			want:    root + "\n",
			wantErr: missingDevUserMsg,
		},
		{
			name:    "fails on an empty file",
			wantErr: missingDevUserMsg,
		},
		{
			name:    "does not treat a short matching line as the user",
			input:   "dev:x:1001:1002\n",
			want:    "dev:x:1001:1002\n",
			wantErr: missingDevUserMsg,
		},
	}
}

func (s *DockerDriverTestSuite) TestUpdatePasswdFile_Lines() {
	tests := append(passwdRewriteCases(), passwdMissingUserCases()...)
	for _, tt := range tests {
		s.Run(tt.name, func() {
			in, out := s.openColonFiles(tt.input)

			info, err := s.driver.updatePasswdFile(&passwordFileUpdateParams{
				passwdIn:      in,
				passwdOut:     out,
				containerUser: "dev",
				localUid:      "1000",
				localGid:      "1000",
			})

			s.Equal(tt.want, s.readColonOutput(out))
			if tt.wantErr != "" {
				s.EqualError(err, tt.wantErr)
				s.Nil(info)
				return
			}
			s.Require().NoError(err)
			s.Equal(tt.wantUID, info.Uid)
			s.Equal(tt.wantGID, info.Gid)
		})
	}
}

func (s *DockerDriverTestSuite) TestUpdatePasswdFile_ReportsHomeDir() {
	in, out := s.openColonFiles("dev:x:1001:1002:Dev:/home/dev:/bin/sh\n")

	info, err := s.driver.updatePasswdFile(&passwordFileUpdateParams{
		passwdIn:      in,
		passwdOut:     out,
		containerUser: "dev",
		localUid:      "1000",
		localGid:      "1000",
	})

	s.Require().NoError(err)
	s.Equal("/home/dev", info.HomeDir)
}

func (s *DockerDriverTestSuite) TestUpdateGroupFile_Lines() {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{
			name:  "rewrites every group with the container gid",
			input: "root:x:0:\n" + "dev:x:1002:alice\n" + "staff:x:1002:bob,carol\n" + "adm:x:4:dev\n",
			want:  "root:x:0:\n" + "dev:x:1000:alice\n" + "staff:x:1000:bob,carol\n" + "adm:x:4:dev\n",
		},
		{
			name:  "copies comments and short lines unchanged",
			input: "# comment\ndev:x:1002\n\n" + "dev:x:1002:\n",
			want:  "# comment\ndev:x:1002\n\n" + "dev:x:1000:\n",
		},
		{
			name:  "keeps colons inside the member list",
			input: "dev:x:1002:a:b\n",
			want:  "dev:x:1000:a:b\n",
		},
		{
			name:  "adds a missing trailing newline",
			input: "dev:x:1002:",
			want:  "dev:x:1000:\n",
		},
		{
			name:  "leaves a file without the gid unchanged",
			input: "root:x:0:\n" + "dev:x:1003:\n",
			want:  "root:x:0:\n" + "dev:x:1003:\n",
		},
		{
			name: "writes nothing for an empty file",
		},
	}

	for _, tt := range tests {
		s.Run(tt.name, func() {
			in, out := s.openColonFiles(tt.input)

			err := s.driver.updateGroupFile(in, out, "1002", "1000")

			s.Require().NoError(err)
			s.Equal(tt.want, s.readColonOutput(out))
		})
	}
}

func (s *DockerDriverTestSuite) TestProcessColonDelimitedFile_ProcessorErrorStops() {
	in, out := s.openColonFiles("a:1\nb:2\nc:3\n")
	boom := errors.New("boom")
	var seen []string

	err := s.driver.processColonDelimitedFile(in, out, 2,
		func(line string, fields []string) (string, bool, error) {
			seen = append(seen, line)
			if fields[0] == "b" {
				return "ignored", true, boom
			}
			return "", false, nil
		})

	s.ErrorIs(err, boom)
	s.Equal([]string{"a:1", "b:2"}, seen)
	s.Equal("a:1\n", s.readColonOutput(out))
}

func (s *DockerDriverTestSuite) TestProcessColonDelimitedFile_ProcessorSeesLineAndFields() {
	in, out := s.openColonFiles("a:b:c:d\n")
	var gotLine string
	var gotFields []string

	err := s.driver.processColonDelimitedFile(in, out, 3,
		func(line string, fields []string) (string, bool, error) {
			gotLine, gotFields = line, fields
			return "", false, nil
		})

	s.Require().NoError(err)
	s.Equal("a:b:c:d", gotLine)
	s.Equal([]string{"a", "b", "c:d"}, gotFields)
	s.Equal("a:b:c:d\n", s.readColonOutput(out))
}

func (s *DockerDriverTestSuite) TestProcessColonDelimitedFile_ShortLineSkipsProcessor() {
	in, out := s.openColonFiles("a:b\n")

	err := s.driver.processColonDelimitedFile(in, out, 3,
		func(string, []string) (string, bool, error) {
			s.Fail("processor must not run for a short line")
			return "", false, nil
		})

	s.Require().NoError(err)
	s.Equal("a:b\n", s.readColonOutput(out))
}

func (s *DockerDriverTestSuite) TestProcessColonDelimitedFile_ModifiedLineIsOnlyWrittenWhenRequested() {
	in, out := s.openColonFiles("a:1\nb:2\n")

	err := s.driver.processColonDelimitedFile(in, out, 2,
		func(_ string, fields []string) (string, bool, error) {
			return "changed", fields[0] == "a", nil
		})

	s.Require().NoError(err)
	s.Equal("changed\nb:2\n", s.readColonOutput(out))
}

func (s *DockerDriverTestSuite) TestProcessColonDelimitedFile_WriteErrorIsReturned() {
	tests := []struct {
		name  string
		input string
		proc  lineProcessor
	}{
		{
			name:  "short line",
			input: "short\n",
			proc:  func(string, []string) (string, bool, error) { return "", false, nil },
		},
		{
			name:  "unmodified line",
			input: "a:1\n",
			proc:  func(string, []string) (string, bool, error) { return "", false, nil },
		},
		{
			name:  "modified line",
			input: "a:1\n",
			proc:  func(string, []string) (string, bool, error) { return "x", true, nil },
		},
	}

	for _, tt := range tests {
		s.Run(tt.name, func() {
			in, out := s.openColonFiles(tt.input)
			s.Require().NoError(out.Close())

			err := s.driver.processColonDelimitedFile(in, out, 2, tt.proc)

			s.ErrorIs(err, os.ErrClosed)
		})
	}
}

func (s *DockerDriverTestSuite) TestProcessColonDelimitedFile_ScannerErrorIsReturned() {
	in, out := s.openColonFiles("a:" + strings.Repeat("x", bufio.MaxScanTokenSize) + "\n")

	err := s.driver.processColonDelimitedFile(in, out, 2,
		func(string, []string) (string, bool, error) { return "", false, nil })

	s.ErrorIs(err, bufio.ErrTooLong)
	s.Empty(s.readColonOutput(out))
}
