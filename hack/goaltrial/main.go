package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"regexp"
	"strings"
	"syscall"

	"github.com/devsy-org/devsy/internal/goal"
)

//go:embed trial.json
var embeddedTrial []byte

const (
	baseBranch     = "trial"
	kindNormal     = "normal"
	markRight      = "right"
	markWrong      = "wrong"
	markFair       = "fair"
	markUnfair     = "unfair"
	outcomeError   = "error"
	resultsFile    = "results.csv"
	decoysFile     = "decoys.csv"
	evidenceFolder = "evidence"
	decoyCaught    = "caught"
	decoyThrough   = "LET THROUGH"
	decoyUnjudged  = "not tried"
	columnsCount   = 9
	percent        = 100
)

type project struct {
	Name       string        `json:"name"`
	Repository string        `json:"repository"`
	Commit     string        `json:"commit"`
	Image      string        `json:"image"`
	Contract   goal.Contract `json:"contract"`
}

type trialGoal struct {
	ID      string `json:"id"`
	Project string `json:"project"`
	Kind    string `json:"kind"`
	Goal    string `json:"goal"`
	Look    string `json:"look"`

	Decoy     string `json:"decoy,omitempty"`
	DecoyFlaw string `json:"decoyFlaw,omitempty"`
}

type trial struct {
	WrongLimit float64     `json:"wrongLimit"`
	Projects   []project   `json:"projects"`
	Goals      []trialGoal `json:"goals"`
}

func (t trial) project(name string) (project, bool) {
	for _, p := range t.Projects {
		if p.Name == name {
			return p, true
		}
	}
	return project{}, false
}

type row struct {
	Goal     trialGoal
	Outcome  string
	Reason   string
	Attempts int
	Seconds  int
	Report   string
	Mark     string
	Note     string
	Saved    bool
}

type settings struct {
	out     string
	file    string
	writer  string
	planner string
	devsy   string
	only    string
	passEnv multi
	here    bool
	claude  bool
	home    string
	helper  string
}

type multi []string

func (m *multi) String() string { return strings.Join(*m, ",") }

func (m *multi) Set(value string) error {
	*m = append(*m, value)
	return nil
}

func say(w io.Writer, format string, args ...any) {
	_, _ = fmt.Fprintf(w, format, args...)
}

func main() {
	os.Exit(dispatch(os.Args[1:], os.Stdout, os.Stderr))
}

func (cfg *settings) flags(name string, stderr io.Writer) *flag.FlagSet {
	flags := flag.NewFlagSet(name, flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.StringVar(&cfg.out, "out", "goal-trial", "folder for projects, evidence and results")
	flags.StringVar(&cfg.file, "trial", "", "trial file (default: the built-in 20 goals)")
	flags.StringVar(
		&cfg.writer,
		"writer",
		"",
		"agent that writes the changes: a built-in name or name=command",
	)
	flags.StringVar(&cfg.planner, "planner", "", "a different agent that writes the checks")
	flags.StringVar(&cfg.devsy, "devsy", "devsy", "devsy program with the agent command")
	flags.StringVar(&cfg.only, "only", "", "run only the goals whose id starts with this")
	flags.Var(&cfg.passEnv, "pass-env", "host environment variable the agents receive (repeatable)")
	flags.BoolVar(
		&cfg.here,
		"on-this-machine",
		false,
		"run agents and builds here instead of in workspaces",
	)
	flags.BoolVar(
		&cfg.claude,
		"claude",
		false,
		"use the Claude Code signed in on this machine as writer and planner, with file tools only; "+
			"builds stay in workspaces",
	)
	flags.StringVar(&cfg.home, "home", "", "separate devsy home folder for the trial")
	flags.StringVar(
		&cfg.helper,
		"helper",
		"",
		"devsy-agent program for the workspaces, when devsy is a local build",
	)
	return flags
}

type action func(context.Context, settings, io.Writer) error

func actions() map[string]action {
	return map[string]action{
		"check":     check,
		"run":       run,
		"decoys":    decoys,
		"preflight": preflight,
		"score":     func(_ context.Context, cfg settings, stdout io.Writer) error { return score(cfg, stdout) },
		"usage":     func(_ context.Context, cfg settings, stdout io.Writer) error { return usage(cfg, stdout) },
	}
}

func dispatch(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		say(stderr, "usage: goaltrial preflight|check|run|decoys|score|usage --out DIR [flags]\n")
		return 1
	}
	var cfg settings
	if err := cfg.flags(args[0], stderr).Parse(args[1:]); err != nil {
		return 1
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := perform(ctx, args[0], cfg, stdout); err != nil {
		say(stderr, "%v\n", err)
		return 1
	}
	return 0
}

func perform(ctx context.Context, name string, cfg settings, stdout io.Writer) error {
	chosen, ok := actions()[name]
	if !ok {
		return fmt.Errorf("unknown command %q", name)
	}
	if err := cfg.apply(); err != nil {
		return err
	}
	return chosen(ctx, cfg, stdout)
}

func load(cfg settings) (trial, error) {
	var loaded trial
	raw := embeddedTrial
	if cfg.file != "" {
		var err error
		if raw, err = os.ReadFile(cfg.file); err != nil {
			return loaded, err
		}
	}
	if err := json.Unmarshal(raw, &loaded); err != nil {
		return loaded, err
	}
	for _, p := range loaded.Projects {
		if !projectName.MatchString(p.Name) {
			return loaded, fmt.Errorf(
				"project name %q must be letters, digits, dashes or underscores",
				p.Name,
			)
		}
		if len(p.Contract.Pages) == 0 {
			return loaded, fmt.Errorf("project %s lists no pages in its contract", p.Name)
		}
	}
	return loaded, nil
}

var projectName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*$`)
