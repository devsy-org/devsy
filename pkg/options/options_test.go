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
		ExpectedAssignments: []string{testEnvHostName + "="},
	},
}

func TestInheritFromEnvironment(t *testing.T) {
	for _, testCase := range inheritFromEnvironmentTestCases {
		t.Run(testCase.Name, func(t *testing.T) {
			runInheritFromEnvironmentTestCase(t, testCase)
		})
	}
}

func TestInheritOptionsFromEnvironment(t *testing.T) {
	t.Setenv("DEVSY_TEST_PROVIDER_HOST", "box")
	t.Setenv("DEVSY_TEST_PROVIDER_PORT", "22")

	tests := []struct {
		name        string
		assignments []string
		options     map[string]bool
		want        []string
	}{
		{
			name:    "uppercase prefix and declared options only",
			options: map[string]bool{testEnvHostName: true},
			want:    []string{testEnvHostAssign},
		},
		{
			name:        "explicit empty assignment wins",
			assignments: []string{"HOST="},
			options:     map[string]bool{testEnvHostName: true},
			want:        []string{"HOST="},
		},
		{
			name:        "no declared options",
			assignments: []string{"USER=workspace"},
			want:        []string{"USER=workspace"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := InheritOptionsFromEnvironment(tt.assignments, tt.options, "devsy_test_provider_")
			assert.DeepEqual(t, got, tt.want)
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
