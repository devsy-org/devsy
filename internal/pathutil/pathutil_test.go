package pathutil

import (
	"testing"

	"github.com/stretchr/testify/suite"
)

type PathUtilSuite struct {
	suite.Suite
}

func TestPathUtilSuite(t *testing.T) {
	suite.Run(t, new(PathUtilSuite))
}

func (s *PathUtilSuite) TestIsWindowsAbs() {
	cases := []struct {
		input string
		want  bool
	}{
		{input: `C:\foo\bar`, want: true},
		{input: `c:/foo/bar`, want: true},
		{input: `Z:`, want: true},
		{input: `\\server\share`, want: true},
		{input: `//server/share`, want: true},
		{input: `1:\not-a-drive`, want: false},
		{input: `/unix/abs`, want: false},
		{input: `relative/path`, want: false},
		{input: ``, want: false},
	}

	for _, tc := range cases {
		s.Equal(tc.want, IsWindowsAbs(tc.input), "input=%q", tc.input)
	}
}
