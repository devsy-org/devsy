package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/devsy-org/devsy/internal/goal"
)

const (
	claudeProgram = "claude"
	dockerProgram = "docker"
	versionFlag   = "--version"
	claudeRun     = claudeProgram + ` -p "$DEVSY_TASK" --output-format json`
	claudeTools   = `--permission-mode acceptEdits --disallowedTools "Bash,WebFetch,WebSearch,Task,NotebookEdit"`
	claudeWriter  = "claude=" + claudeRun + ` --allowedTools "Read,Edit,Write,Glob,Grep" ` + claudeTools
	claudePlan    = "claude-planner=" + claudeRun + ` --allowedTools "Read,Write,Glob,Grep" ` + claudeTools
	usageFile     = "usage.csv"
	stepTimeout   = 3 * time.Minute
	shownTail     = 400
	costDigits    = 4
	signInStep    = "claude sign-in"
	providerStep  = "docker provider"
)

var costPattern = regexp.MustCompile(`"total_cost_usd":\s*([0-9.eE+-]+)`)

func exportPath(variable, value string) error {
	if value == "" {
		return nil
	}
	absolute, err := filepath.Abs(value)
	if err != nil {
		return err
	}
	return os.Setenv(variable, absolute)
}

func (cfg *settings) apply() error {
	if cfg.claude && cfg.here {
		return errors.New("--claude keeps builds in workspaces; leave out --on-this-machine")
	}
	if cfg.claude {
		cfg.writer, cfg.planner = claudeWriter, claudePlan
	}
	if cfg.home != "" {
		if err := os.MkdirAll(cfg.home, 0o750); err != nil {
			return err
		}
	}
	if err := errors.Join(
		exportPath("DEVSY_HOME", cfg.home),
		exportPath("DEVSY_AGENT_BINARY", cfg.helper),
	); err != nil {
		return err
	}
	if !strings.ContainsRune(cfg.devsy, filepath.Separator) {
		return nil
	}
	devsy, err := filepath.Abs(cfg.devsy)
	cfg.devsy = devsy
	return err
}

type preflightStep struct {
	name string
	args []string
}

func (step preflightStep) report(text string, err error) (line string, ok bool) {
	switch {
	case step.name == providerStep && err != nil && strings.Contains(text, "already exists"):
		return fmt.Sprintf("ok      %s (already added)\n", step.name), true
	case step.name == signInStep && err == nil:
		return fmt.Sprintf("ok      %s, usage of this check: $%s\n", step.name, cost(text)), true
	case err != nil:
		return fmt.Sprintf("FAILED  %s: %v: %s\n", step.name, err, lastLines(text, 3)), false
	}
	return fmt.Sprintf("ok      %s: %s\n", step.name, lastLines(text, 1)), true
}

func (step preflightStep) run(ctx context.Context) (string, bool) {
	ctx, cancel := context.WithTimeout(ctx, stepTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, step.args[0], step.args[1:]...).CombinedOutput()
	return step.report(strings.TrimSpace(string(out)), err)
}

func preflight(ctx context.Context, cfg settings, stdout io.Writer) error {
	steps := []preflightStep{
		{"git", []string{"git", versionFlag}},
		{
			dockerProgram,
			[]string{
				dockerProgram,
				"version",
				"--format",
				"{{.Server.Version}} {{.Server.Os}}/{{.Server.Arch}}",
			},
		},
		{"devsy", []string{cfg.devsy, versionFlag}},
		{providerStep, []string{cfg.devsy, "provider", "add", dockerProgram}},
		{claudeProgram, []string{claudeProgram, versionFlag}},
		{signInStep, []string{
			claudeProgram, "-p", "Reply with the single word ready.", "--output-format", "json",
		}},
	}
	failed := 0
	for _, step := range steps {
		line, ok := step.run(ctx)
		say(stdout, "%s", line)
		if !ok {
			failed++
		}
	}
	if browser, err := goal.Browser(); err != nil {
		failed++
		say(stdout, "FAILED  browser: %v\n", err)
	} else {
		say(stdout, "ok      browser: %s\n", browser)
	}
	if failed > 0 {
		return fmt.Errorf("%d checks failed", failed)
	}
	return nil
}

func lastLines(text string, count int) string {
	lines := strings.Split(text, "\n")
	if len(lines) > count {
		lines = lines[len(lines)-count:]
	}
	joined := strings.Join(lines, " | ")
	if len(joined) > shownTail {
		joined = joined[len(joined)-shownTail:]
	}
	return joined
}

func costs(text string) (runs int, spent float64) {
	for _, match := range costPattern.FindAllStringSubmatch(text, -1) {
		if value, err := strconv.ParseFloat(match[1], 64); err == nil {
			runs++
			spent += value
		}
	}
	return runs, spent
}

func cost(text string) string {
	_, spent := costs(text)
	return strconv.FormatFloat(spent, 'f', costDigits, 64)
}

func goalCosts(dir string) (runs int, spent float64) {
	agents, _ := filepath.Glob(filepath.Join(dir, "*", "agent.log"))
	planners, _ := filepath.Glob(filepath.Join(dir, "*", "planner.log"))
	for _, path := range append(agents, planners...) {
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		fileRuns, fileSpent := costs(string(raw))
		runs += fileRuns
		spent += fileSpent
	}
	return runs, spent
}

func usage(cfg settings, stdout io.Writer) error {
	root := filepath.Join(cfg.out, evidenceFolder)
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	lines := [][]string{{"id", "agent_runs", "usd"}}
	total := 0.0
	for _, entry := range entries {
		runs, spent := goalCosts(filepath.Join(root, entry.Name()))
		if runs == 0 {
			continue
		}
		total += spent
		lines = append(lines, []string{
			entry.Name(), strconv.Itoa(runs), strconv.FormatFloat(spent, 'f', costDigits, 64),
		})
	}
	if err := writeCSV(filepath.Join(cfg.out, usageFile), lines); err != nil {
		return err
	}
	goals := len(lines) - 1
	if goals == 0 {
		say(stdout, "No agent usage was recorded.\n")
		return nil
	}
	say(
		stdout,
		"\nUsage so far: $%.2f at API prices over %d goals, $%.2f a goal on average (%s).\n",
		total,
		goals,
		total/float64(goals),
		filepath.Join(cfg.out, usageFile),
	)
	return nil
}
