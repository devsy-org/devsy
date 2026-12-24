package homedir

import (
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/suite"
	gotoolsassert "gotest.tools/assert"
)

const userProfileValue = "userProfile"

func TestUserHomeDir(t *testing.T) {
	type input struct {
		home, userProfile string
	}

	type testCase struct {
		Name   string
		Input  input
		Expect string
	}

	testCases := []testCase{
		{
			// $HOME is preferred on every platform
			Name: "both HOME and USERPROFILE are set",
			Input: input{
				home:        "home",
				userProfile: userProfileValue,
			},
			Expect: "home",
		},
	}
	if runtime.GOOS == "windows" {
		// On Windows, after $HOME, %userprofile% value is checked
		testCases = append(testCases, testCase{
			Name: "HOME is unset and USERPROFILE is set",
			Input: input{
				home:        "",
				userProfile: userProfileValue,
			},
			Expect: userProfileValue,
		})
	}

	for _, test := range testCases {
		t.Run(test.Name, func(t *testing.T) {
			t.Setenv("HOME", test.Input.home)
			t.Setenv("USERPROFILE", test.Input.userProfile)

			got, err := UserHomeDir()
			gotoolsassert.NilError(t, err, test.Name)
			gotoolsassert.Equal(t, test.Expect, got)
		})
	}
}

type ExpandTildeSuite struct {
	suite.Suite
	home string
}

func TestExpandTildeSuite(t *testing.T) {
	suite.Run(t, new(ExpandTildeSuite))
}

func (s *ExpandTildeSuite) SetupSuite() {
	home, err := UserHomeDir()
	s.Require().NoError(err)
	s.home = home
}

func (s *ExpandTildeSuite) TestExpandsTildeSlash() {
	got := ExpandTilde("~/foo.sock")
	s.Equal(filepath.Join(s.home, "foo.sock"), got)
}

func (s *ExpandTildeSuite) TestExpandsBareTilde() {
	got := ExpandTilde("~")
	s.Equal(s.home, got)
}

func (s *ExpandTildeSuite) TestNoExpansionForAbsolutePath() {
	got := ExpandTilde("/tmp/ssh-agent.sock")
	s.Equal("/tmp/ssh-agent.sock", got)
}

func (s *ExpandTildeSuite) TestEmptyReturnsEmpty() {
	got := ExpandTilde("")
	s.Empty(got)
}

func (s *ExpandTildeSuite) TestNoExpansionForRelativePath() {
	got := ExpandTilde("./local.sock")
	s.Equal("./local.sock", got)
}

func (s *ExpandTildeSuite) TestNoExpansionForTildeUser() {
	got := ExpandTilde("~otheruser/foo")
	s.Equal("~otheruser/foo", got)
}

func (s *ExpandTildeSuite) TestExpandsHomeEnvVar() {
	s.T().Setenv("HOME", s.home)
	got := ExpandTilde("$HOME/foo.sock")
	s.Equal(filepath.Join(s.home, "foo.sock"), got)
}

func (s *ExpandTildeSuite) TestExpandsBracedHomeEnvVar() {
	s.T().Setenv("HOME", s.home)
	got := ExpandTilde("${HOME}/foo.sock")
	s.Equal(filepath.Join(s.home, "foo.sock"), got)
}
