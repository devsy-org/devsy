package options

import (
	"os"
	"testing"

	"github.com/stretchr/testify/suite"
	"gotest.tools/assert"
)

type assignmentTestCase struct {
	Name string

	Names                     []string
	Assignments               []string
	EnvironmentVariablePrefix string
	NotInEnvironment          []string
	Environment               map[string]string

	ExpectedAssignments []string
}

const (
	testEnvHostName   = "HOST"
	testEnvHostAssign = "HOST=box"
	testEnvSSHPrefix  = "DEVSY_PROVIDER_SSH_"
	testEnvSSHHostVar = "DEVSY_PROVIDER_SSH_HOST"
)

var inheritFromEnvironmentTestCases = []assignmentTestCase{
	{
		Name: "assigned, not in the environment",
		Names: []string{
			testEnvHostName,
		},
		Assignments: []string{
			testEnvHostAssign,
		},
		EnvironmentVariablePrefix: testEnvSSHPrefix,
		NotInEnvironment: []string{
			testEnvSSHHostVar,
		},
		Environment: map[string]string{},
		ExpectedAssignments: []string{
			testEnvHostAssign,
		},
	},
	{
		Name: "not assigned, not in the environment",
		Names: []string{
			testEnvHostName,
		},
		Assignments:               []string{},
		EnvironmentVariablePrefix: testEnvSSHPrefix,
		NotInEnvironment: []string{
			testEnvSSHHostVar,
		},
		Environment:         map[string]string{},
		ExpectedAssignments: []string{},
	},
	{
		Name: "assigned, in the environment",
		Names: []string{
			testEnvHostName,
		},
		Assignments: []string{
			testEnvHostAssign,
		},
		EnvironmentVariablePrefix: testEnvSSHPrefix,
		NotInEnvironment:          []string{},
		Environment: map[string]string{
			testEnvSSHHostVar: "another-box",
		},
		ExpectedAssignments: []string{
			testEnvHostAssign,
		},
	},
	{
		Name: "not assigned, in the environment",
		Names: []string{
			testEnvHostName,
		},
		Assignments:               []string{},
		EnvironmentVariablePrefix: testEnvSSHPrefix,
		NotInEnvironment:          []string{},
		Environment: map[string]string{
			testEnvSSHHostVar: "another-box",
		},
		ExpectedAssignments: []string{
			"HOST=another-box",
		},
	},
	{
		Name:                      "empty environment value is inherited",
		Names:                     []string{testEnvHostName},
		EnvironmentVariablePrefix: testEnvSSHPrefix,
		Environment: map[string]string{
			testEnvSSHHostVar: "",
		},
		ExpectedAssignments: []string{"HOST="},
	},
}

func TestInheritFromEnvironment(t *testing.T) {
	for _, testCase := range inheritFromEnvironmentTestCases {
		t.Run(testCase.Name, func(t *testing.T) {
			runInheritFromEnvironmentTestCase(t, testCase)
		})
	}
}

type InheritFromEnvironmentTestSuite struct {
	suite.Suite
}

func TestInheritFromEnvironmentTestSuite(t *testing.T) {
	suite.Run(t, new(InheritFromEnvironmentTestSuite))
}

func (s *InheritFromEnvironmentTestSuite) TestPreservesWorkspaceAssignment() {
	s.T().Setenv("GIT_AUTHOR_NAME", "host")
	got := InheritFromEnvironment(
		[]string{"GIT_AUTHOR_NAME=workspace"},
		GitIdentityEnvVars,
		"",
	)
	s.Assert().Equal([]string{"GIT_AUTHOR_NAME=workspace"}, got)
}

func runInheritFromEnvironmentTestCase(t *testing.T, testCase assignmentTestCase) {
	for _, k := range testCase.NotInEnvironment {
		err := os.Unsetenv(k)
		if err != nil {
			t.Fatalf("unexpected error %v in %s", err, testCase.Name)
		}
	}
	for k, v := range testCase.Environment {
		err := os.Setenv(k, v)
		if err != nil {
			t.Fatalf("unexpected error %v in %s", err, testCase.Name)
		}
	}

	result := InheritFromEnvironment(
		testCase.Assignments,
		testCase.Names,
		testCase.EnvironmentVariablePrefix,
	)

	assert.DeepEqual(t, result, testCase.ExpectedAssignments)
}
