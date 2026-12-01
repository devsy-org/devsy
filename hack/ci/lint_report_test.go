package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
	"gopkg.in/yaml.v3"
)

const (
	lintFindingsJSON = `{"Issues":[` +
		`{"FromLinter":"revive","Pos":{"Filename":"pkg/a.go"}},` +
		`{"FromLinter":"revive","Pos":{"Filename":"pkg/a.go"}},` +
		`{"FromLinter":"gosec","Pos":{"Filename":"pkg/b.go"}}]}`
	lintNoFindingsJSON = `{"Issues":[]}`
	lintJSONFlag       = "--output.json.path="
	lintTextFlag       = "--output.text.path=stdout"
	lintStrayArg       = "stray"
)

// lintExit is the error a failed process reports through ExitCode.
type lintExit int

func (e lintExit) Error() string { return fmt.Sprintf("exit status %d", int(e)) }

func (e lintExit) ExitCode() int { return int(e) }

// lintFakeRunner stands in for golangci-lint: it writes report to the path
// named by --output.json.path, when set, and returns err.
type lintFakeRunner struct {
	report string
	err    error
	spec   commandSpec
}

func (f *lintFakeRunner) Run(_ context.Context, spec commandSpec) error {
	f.spec = spec
	for _, arg := range spec.Args {
		path, ok := strings.CutPrefix(arg, lintJSONFlag)
		if ok && f.report != "" {
			if err := os.WriteFile(
				filepath.Join(spec.Dir, path),
				[]byte(f.report),
				0o600,
			); err != nil {
				return err
			}
		}
	}
	return f.err
}

type lintReportSuite struct {
	suite.Suite
	dir     string
	stdout  bytes.Buffer
	stderr  bytes.Buffer
	runner  *lintFakeRunner
	summary string
}

func TestLintReportSuite(t *testing.T) {
	t.Parallel()
	suite.Run(t, new(lintReportSuite))
}

func (s *lintReportSuite) SetupTest() {
	s.dir = s.T().TempDir()
	s.stdout.Reset()
	s.stderr.Reset()
	s.runner = &lintFakeRunner{}
	s.summary = filepath.Join(s.dir, "summary.md")
}

func (s *lintReportSuite) TestFindingsAreReportedNotFailed() {
	s.runner.report, s.runner.err = lintFindingsJSON, lintExit(1)

	s.Require().NoError(s.reporter().run(s.flags()))

	summary := s.readSummary()
	s.Contains(summary, "3 findings in 2 files")
	s.Contains(summary, "| `revive` | 2 |")
	s.Contains(summary, "| `gosec` | 1 |")
	s.Contains(summary, "| `pkg/a.go` | 2 |")
	s.Less(strings.Index(summary, "`revive`"), strings.Index(summary, "`gosec`"))
	_, err := os.Stat(filepath.Join(s.dir, defaultLintReportPath))
	s.Require().NoError(err, "the full JSON report stays on disk for the artifact")
}

func (s *lintReportSuite) TestCleanRunReportsZero() {
	s.runner.report = lintNoFindingsJSON

	s.Require().NoError(s.reporter().run(s.flags()))

	s.Contains(s.readSummary(), "0 findings in 0 files")
}

func (s *lintReportSuite) TestRunsTheWholeTreeWithTheRepoConfig() {
	s.runner.report = lintNoFindingsJSON

	s.Require().NoError(s.reporter().run(s.flags()))

	s.Equal(golangciLintBinary, s.runner.spec.Name)
	s.Equal(s.dir, s.runner.spec.Dir)
	s.Equal(
		[]string{
			"run",
			lintTextFlag,
			lintJSONFlag + defaultLintReportPath,
			"--max-issues-per-linter=0",
			"--max-same-issues=0",
			"./...",
		},
		s.runner.spec.Args,
	)
	for _, arg := range s.runner.spec.Args {
		s.NotContains(arg, "new", "only-new-issues must stay off")
		s.NotContains(arg, "--config", "the repo config is found by golangci-lint itself")
	}
}

func (s *lintReportSuite) TestIncompleteRunFails() {
	for _, status := range []int{2, 3, 5, 7, 127} {
		s.Run(fmt.Sprintf("status %d", status), func() {
			s.runner.report, s.runner.err = lintNoFindingsJSON, lintExit(status)

			err := s.reporter().run(s.flags())

			s.Require().ErrorIs(err, errLintStatus)
			s.NoFileExists(s.summary, "a failed run must not publish zero findings")
		})
	}
}

func (s *lintReportSuite) TestProcessThatNeverRanFails() {
	s.runner.err = errors.New("exec: \"golangci-lint\": executable file not found in $PATH")

	s.Require().ErrorIs(s.reporter().run(s.flags()), errLintStatus)
	s.NoFileExists(s.summary)
}

func (s *lintReportSuite) TestMissingOrBrokenReportFails() {
	s.runner.err = lintExit(1)
	s.Require().ErrorIs(s.reporter().run(s.flags()), errLintReportRead)

	s.runner.report = "not json"
	s.Require().ErrorIs(s.reporter().run(s.flags()), errLintReportRead)
	s.NoFileExists(s.summary)
}

func (s *lintReportSuite) TestStatusAndReportMustAgree() {
	s.runner.report, s.runner.err = lintNoFindingsJSON, lintExit(1)
	s.Require().ErrorIs(s.reporter().run(s.flags()), errLintInconsistent)

	s.runner.report, s.runner.err = lintFindingsJSON, nil
	s.Require().ErrorIs(s.reporter().run(s.flags()), errLintInconsistent)
	s.NoFileExists(s.summary)
}

func (s *lintReportSuite) TestSummaryFallsBackToTheStepSummaryVariable() {
	s.runner.report = lintNoFindingsJSON
	r := s.reporter()
	r.env = func(name string) string {
		if name == stepSummaryEnv {
			return s.summary
		}
		return ""
	}
	flags := s.flags()
	flags.summary = ""

	s.Require().NoError(r.run(flags))

	s.Contains(s.readSummary(), "0 findings")
}

func (s *lintReportSuite) TestSummaryGoesToStdoutWithoutAFile() {
	s.runner.report = lintFindingsJSON
	s.runner.err = lintExit(1)
	flags := s.flags()
	flags.summary = ""

	s.Require().NoError(s.reporter().run(flags))

	s.Contains(s.stdout.String(), "3 findings in 2 files")
}

func (s *lintReportSuite) TestSummaryAppendsToExistingContent() {
	s.Require().NoError(os.WriteFile(s.summary, []byte("earlier step\n"), 0o600))
	s.runner.report = lintNoFindingsJSON

	s.Require().NoError(s.reporter().run(s.flags()))

	s.True(strings.HasPrefix(s.readSummary(), "earlier step\n"))
}

func (s *lintReportSuite) TestFileListIsCappedAndSaysSo() {
	var issues []string
	for i := range 5 {
		issues = append(
			issues,
			fmt.Sprintf(`{"FromLinter":"revive","Pos":{"Filename":"f%d.go"}}`, i),
		)
	}
	findings, err := readLintFindingsFrom(`{"Issues":[` + strings.Join(issues, ",") + `]}`)
	s.Require().NoError(err)

	capped := renderLintSummary(findings, 2)
	all := renderLintSummary(findings, 0)

	s.Contains(capped, "3 more rows are in the JSON report artifact")
	s.NotContains(capped, "f4.go")
	s.NotContains(all, "more rows")
	s.Contains(all, "f4.go")
}

func readLintFindingsFrom(data string) (lintFindings, error) {
	var findings lintFindings
	err := json.Unmarshal([]byte(data), &findings)
	return findings, err
}

func (s *lintReportSuite) TestCountsSortByCountThenName() {
	got := sortedCounts(map[string]int{"b": 1, "a": 1, "c": 3})

	s.Equal([]namedCount{{"c", 3}, {"a", 1}, {"b", 1}}, got)
}

func (s *lintReportSuite) TestFlagValidation() {
	_, err := parseLintReportFlags([]string{lintStrayArg}, &s.stderr)
	s.Require().ErrorIs(err, errLintArgs)

	flags, err := parseLintReportFlags(nil, &s.stderr)
	s.Require().NoError(err)
	s.Equal(lintReportFlags{report: defaultLintReportPath}, flags)
}

func (s *lintReportSuite) TestCompileErrorsFailTheRun() {
	s.runner.report = `{"Issues":[` +
		`{"FromLinter":"typecheck","Pos":{"Filename":"pkg/a.go"}},` +
		`{"FromLinter":"revive","Pos":{"Filename":"pkg/b.go"}}]}`
	s.runner.err = lintExit(1)

	err := s.reporter().run(s.flags())

	s.Require().ErrorIs(err, errLintBuild)
	s.NoFileExists(s.summary, "a build error must not publish as a finding")
	_, statErr := os.Stat(filepath.Join(s.dir, defaultLintReportPath))
	s.Require().NoError(statErr, "the JSON report is kept for the artifact")
}

func (s *lintReportSuite) TestReportWithoutAnIssuesArrayFails() {
	for name, report := range map[string]string{
		"empty object":  `{}`,
		"null issues":   `{"Issues":null}`,
		"null document": setupNullDoc,
	} {
		s.Run(name, func() {
			s.runner.report, s.runner.err = report, nil

			s.Require().ErrorIs(s.reporter().run(s.flags()), errLintReportRead)
			s.NoFileExists(s.summary)
		})
	}
}

func (s *lintReportSuite) TestTableCellsAreEscaped() {
	got := tableCell("a|b`c\nd")

	s.Equal("a\\|b'c d", got)
}

func (s *lintReportSuite) TestWorkflowCommandTextIsEscaped() {
	got := escapeWorkflowCommand("50%\r\n::error::forged")

	s.Equal("50%25%0D%0A::error::forged", got)
	s.NotContains(got, "\n")
}

func (s *lintReportSuite) TestCLIExitCodes() {
	s.Equal(2, lintReportCLI([]string{lintStrayArg}, &s.stdout, &s.stderr))
}

func (s *lintReportSuite) reporter() lintReporter {
	return lintReporter{
		runner: s.runner,
		env:    func(string) string { return "" },
		root:   s.dir,
		stdout: &s.stdout,
		stderr: &s.stderr,
	}
}

func (s *lintReportSuite) flags() lintReportFlags {
	return lintReportFlags{report: defaultLintReportPath, summary: s.summary}
}

func (s *lintReportSuite) readSummary() string {
	data, err := os.ReadFile(s.summary)
	s.Require().NoError(err)
	return string(data)
}

type lintWorkflowFile struct {
	On   map[string]any `yaml:"on"`
	Jobs map[string]struct {
		Needs       any    `yaml:"needs"`
		If          string `yaml:"if"`
		Permissions any    `yaml:"permissions"`
	} `yaml:"jobs"`
}

func loadLintWorkflow(t *testing.T, name string) lintWorkflowFile {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", name))
	require.NoError(t, err)
	var wf lintWorkflowFile
	require.NoError(t, yaml.Unmarshal(data, &wf))
	return wf
}

// The weekly report must stay out of pull requests, pushes and the required
// check, so a lint backlog can never block a merge.
func TestLintReportWorkflowIsNonBlocking(t *testing.T) {
	t.Parallel()
	report := loadLintWorkflow(t, "lint-report.yml")

	require.Len(t, report.On, 2)
	require.Contains(t, report.On, "schedule")
	require.Contains(t, report.On, "workflow_dispatch")
	require.Len(t, report.Jobs, 1)
	for _, job := range report.Jobs {
		require.Equal(t, map[string]any{"contents": "read"}, job.Permissions)
	}

	pr := loadLintWorkflow(t, "pr-ci.yml")
	for name, job := range pr.Jobs {
		require.NotContains(t, name, "lint-report", "the report is not a job of pr-ci.yml")
		require.NotContains(
			t,
			fmt.Sprint(job.Needs),
			"lint-report",
			"job %s needs the report",
			name,
		)
	}
}
