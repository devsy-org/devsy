package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const (
	lintReportFlagSet     = "lint-report"
	golangciLintBinary    = "golangci-lint"
	stepSummaryEnv        = "GITHUB_STEP_SUMMARY"
	defaultLintReportPath = "lint-report.json"
	defaultLintMaxFiles   = 100
	lintExitClean         = 0
	lintExitFindings      = 1
	lintSummaryFileMode   = 0o644
)

var (
	errLintStatus       = errors.New("golangci-lint did not complete a lint run")
	errLintReportRead   = errors.New("cannot read the golangci-lint JSON report")
	errLintInconsistent = errors.New("golangci-lint exit status and JSON report disagree")
	errLintMaxFiles     = errors.New("max-files must not be negative")
	errLintArgs         = errors.New("unexpected positional arguments")
)

// lintReportFlags holds the parsed flags of `ci lint-report`.
type lintReportFlags struct {
	report   string
	summary  string
	maxFiles int
}

// lintPosition is where a finding sits in the tree.
type lintPosition struct {
	Filename string `json:"Filename"`
}

// lintIssue is one finding of the golangci-lint JSON report.
type lintIssue struct {
	Linter string       `json:"FromLinter"`
	Pos    lintPosition `json:"Pos"`
}

// lintFindings is the part of the golangci-lint JSON report the summary needs.
type lintFindings struct {
	Issues []lintIssue `json:"Issues"`
}

// namedCount is a linter or file name with its number of findings.
type namedCount struct {
	Name  string
	Count int
}

// lintReporter runs a whole-tree lint and publishes what it found. It never
// reports a finding as a failure: findings are the product. It fails only when
// the lint run itself did not finish, so a config or build error cannot pass
// as zero findings.
type lintReporter struct {
	runner commandRunner
	env    func(string) string
	root   string
	stdout io.Writer
	stderr io.Writer
}

func lintReportCLI(args []string, stdout, stderr io.Writer) int {
	flags, err := parseLintReportFlags(args, stderr)
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if err != nil {
		return 2
	}
	root, err := os.Getwd()
	if err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return 1
	}
	reporter := lintReporter{
		runner: execRunner{},
		env:    os.Getenv,
		root:   root,
		stdout: stdout,
		stderr: stderr,
	}
	if err = reporter.run(flags); err != nil {
		_, _ = fmt.Fprintf(stdout, "::error::%v\n", err)
		return 1
	}
	return 0
}

func parseLintReportFlags(args []string, stderr io.Writer) (lintReportFlags, error) {
	var f lintReportFlags
	fs := flag.NewFlagSet(lintReportFlagSet, flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&f.report, "report", defaultLintReportPath, "path of the full JSON report")
	fs.StringVar(
		&f.summary,
		"summary",
		"",
		"file to append the summary to, default $GITHUB_STEP_SUMMARY",
	)
	fs.IntVar(
		&f.maxFiles,
		"max-files",
		defaultLintMaxFiles,
		"files listed in the summary, 0 for all",
	)
	if err := fs.Parse(args); err != nil {
		return lintReportFlags{}, err
	}
	if fs.NArg() != 0 {
		_, _ = fmt.Fprintf(
			stderr,
			"lint-report: %v: %s\n",
			errLintArgs,
			strings.Join(fs.Args(), " "),
		)
		return lintReportFlags{}, errLintArgs
	}
	if f.maxFiles < 0 {
		_, _ = fmt.Fprintf(stderr, "lint-report: %v\n", errLintMaxFiles)
		return lintReportFlags{}, errLintMaxFiles
	}
	return f, nil
}

func (r lintReporter) run(flags lintReportFlags) error {
	status, err := r.lint(flags.report)
	if err != nil {
		return err
	}
	findings, err := readLintFindings(r.path(flags.report))
	if err != nil {
		return err
	}
	if (status == lintExitFindings) != (len(findings.Issues) > 0) {
		return fmt.Errorf(
			"%w: status %d, %d findings",
			errLintInconsistent,
			status,
			len(findings.Issues),
		)
	}
	return r.publish(flags, findings)
}

// lint runs golangci-lint over the whole tree with the repository config and
// returns its exit status, which is 0 or 1 for a completed run.
func (r lintReporter) lint(report string) (int, error) {
	err := r.runner.Run(context.Background(), commandSpec{
		Name: golangciLintBinary,
		Args: []string{
			"run",
			"--output.text.path=stdout",
			"--output.json.path=" + report,
			"./...",
		},
		Dir:    r.root,
		Stdout: r.stdout,
		Stderr: r.stderr,
	})
	status := lintExitStatus(err)
	if status == lintExitClean || status == lintExitFindings {
		return status, nil
	}
	return status, fmt.Errorf("%w: %w", errLintStatus, err)
}

// lintExitStatus returns the process exit status carried by err, or -1 when
// err says the process never ran to an exit.
func lintExitStatus(err error) int {
	if err == nil {
		return lintExitClean
	}
	var exited interface{ ExitCode() int }
	if errors.As(err, &exited) {
		return exited.ExitCode()
	}
	return -1
}

func (r lintReporter) path(name string) string {
	if filepath.IsAbs(name) {
		return name
	}
	return filepath.Join(r.root, name)
}

func readLintFindings(path string) (lintFindings, error) {
	var findings lintFindings
	data, err := os.ReadFile(path)
	if err != nil {
		return findings, fmt.Errorf("%w: %w", errLintReportRead, err)
	}
	if err = json.Unmarshal(data, &findings); err != nil {
		return findings, fmt.Errorf("%w: %w", errLintReportRead, err)
	}
	return findings, nil
}

func (r lintReporter) publish(flags lintReportFlags, findings lintFindings) error {
	summary := renderLintSummary(findings, flags.maxFiles)
	path := flags.summary
	if path == "" {
		path = r.env(stepSummaryEnv)
	}
	if path == "" {
		_, err := io.WriteString(r.stdout, summary)
		return err
	}
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, lintSummaryFileMode)
	if err != nil {
		return fmt.Errorf("open summary: %w", err)
	}
	if _, err = io.WriteString(file, summary); err != nil {
		return errors.Join(fmt.Errorf("write summary: %w", err), file.Close())
	}
	return file.Close()
}

// renderLintSummary formats per-linter and per-file counts as Markdown.
func renderLintSummary(findings lintFindings, maxFiles int) string {
	linters := map[string]int{}
	files := map[string]int{}
	for _, issue := range findings.Issues {
		linters[issue.Linter]++
		files[issue.Pos.Filename]++
	}
	var out bytes.Buffer
	_, _ = fmt.Fprintf(
		&out,
		"## Full lint report\n\n%d findings in %d files, without only-new-issues.\n",
		len(findings.Issues),
		len(files),
	)
	writeCountTable(&out, "Linter", sortedCounts(linters), 0)
	writeCountTable(&out, "File", sortedCounts(files), maxFiles)
	return out.String()
}

// sortedCounts orders by count, largest first, then by name.
func sortedCounts(counts map[string]int) []namedCount {
	sorted := make([]namedCount, 0, len(counts))
	for name, count := range counts {
		sorted = append(sorted, namedCount{Name: name, Count: count})
	}
	slices.SortFunc(sorted, func(a, b namedCount) int {
		if a.Count != b.Count {
			return b.Count - a.Count
		}
		return strings.Compare(a.Name, b.Name)
	})
	return sorted
}

// writeCountTable writes a two-column table of at most limit rows, all rows
// when limit is 0, and says how many rows it left out.
func writeCountTable(out *bytes.Buffer, title string, rows []namedCount, limit int) {
	if len(rows) == 0 {
		return
	}
	shown := rows
	if limit > 0 && len(rows) > limit {
		shown = rows[:limit]
	}
	_, _ = fmt.Fprintf(out, "\n| %s | Findings |\n| --- | ---: |\n", title)
	for _, row := range shown {
		_, _ = fmt.Fprintf(out, "| `%s` | %d |\n", row.Name, row.Count)
	}
	if omitted := len(rows) - len(shown); omitted > 0 {
		_, _ = fmt.Fprintf(out, "\n%d more rows are in the JSON report artifact.\n", omitted)
	}
}
