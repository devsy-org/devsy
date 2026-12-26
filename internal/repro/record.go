package repro

import (
	"context"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/devsy-org/devsy/internal/secretmask"
	"github.com/devsy-org/devsy/pkg/log"
)

type Verdict string

const (
	VerdictReproduced    Verdict = "reproduced"
	VerdictNotReproduced Verdict = "not reproduced"
	VerdictRecorded      Verdict = "recorded"
	VerdictIncomplete    Verdict = "incomplete"
)

type Environment struct {
	DevsyVersion string            `json:"devsyVersion"`
	Provider     string            `json:"provider"`
	Image        string            `json:"image,omitempty"`
	ImageDigest  string            `json:"imageDigest,omitempty"`
	Details      map[string]string `json:"details,omitempty"`
}

type StepResult struct {
	Name       string `json:"name,omitempty"`
	Command    string `json:"command"`
	Check      bool   `json:"check,omitempty"`
	Passed     bool   `json:"passed"`
	ExitCode   int    `json:"exitCode"`
	DurationMS int64  `json:"durationMs"`
	TimedOut   bool   `json:"timedOut,omitempty"`
	Skipped    bool   `json:"skipped,omitempty"`
	Output     string `json:"output"`
}

type Record struct {
	Verdict     Verdict      `json:"verdict"`
	Reason      string       `json:"reason,omitempty"`
	Commit      string       `json:"commit,omitempty"`
	StartedAt   time.Time    `json:"startedAt"`
	Environment Environment  `json:"environment"`
	Recipe      Recipe       `json:"recipe"`
	Steps       []StepResult `json:"steps"`
}

type Execution struct {
	ExitCode int
	Duration time.Duration
	TimedOut bool
}

type Output interface {
	io.Writer
	String() string
}

type Runner struct {
	Exec        func(ctx context.Context, command string, timeout time.Duration, out io.Writer) (Execution, error)
	NewOutput   func() Output
	StepTimeout time.Duration
}

func (r Runner) Run(ctx context.Context, record *Record) error {
	stopped := ""
	for i, step := range record.Recipe.Steps {
		result := StepResult{Name: step.Name, Command: step.Run, Check: step.isCheck()}
		if stopped != "" {
			result.Skipped = true
			record.Steps = append(record.Steps, result)
			continue
		}
		log.Infof("running step %s of %d", stepLabel(i, step.Name), len(record.Recipe.Steps))
		out := r.NewOutput()
		execution, err := r.Exec(ctx, step.Run, step.timeout(r.StepTimeout), out)
		if err != nil {
			return err
		}
		result.ExitCode = execution.ExitCode
		result.DurationMS = execution.Duration.Milliseconds()
		result.TimedOut = execution.TimedOut
		result.Output = out.String()
		result.Passed = passed(step, execution, result.Output)
		record.Steps = append(record.Steps, result)
		if !result.Passed && !step.isCheck() {
			stopped = "setup step " + stepLabel(i, step.Name) + " failed"
		}
	}
	record.Verdict, record.Reason = verdict(record.Steps, stopped)
	return nil
}

func passed(step Step, execution Execution, output string) bool {
	if execution.TimedOut {
		return false
	}
	if !step.isCheck() {
		return execution.ExitCode == 0
	}
	if step.ExpectExit != nil && execution.ExitCode != *step.ExpectExit {
		return false
	}
	return strings.Contains(output, step.ExpectOutput)
}

func stepLabel(index int, name string) string {
	if name == "" {
		return strconv.Itoa(index + 1)
	}
	return strconv.Itoa(index+1) + " (" + name + ")"
}

func verdict(steps []StepResult, stopped string) (outcome Verdict, reason string) {
	if stopped != "" {
		return VerdictIncomplete, stopped
	}
	checks := 0
	for i, step := range steps {
		if !step.Check {
			continue
		}
		checks++
		if step.TimedOut {
			return VerdictIncomplete, "check " + stepLabel(i, step.Name) + " timed out"
		}
		if !step.Passed {
			return VerdictNotReproduced, "check " + stepLabel(i, step.Name) + " did not match"
		}
	}
	if checks == 0 {
		return VerdictRecorded, ""
	}
	return VerdictReproduced, ""
}

func (r Record) Scrubbed(hostEnv []string) Record {
	redactor := secretmask.NewEnvironmentRedactor(hostEnv)
	clean := func(value string) string { return scrubWith(redactor, value) }

	r.Reason = clean(r.Reason)
	r.Recipe.Repository = clean(r.Recipe.Repository)
	r.Recipe.Issue = clean(r.Recipe.Issue)
	env := make(map[string]string, len(r.Recipe.Env))
	for name, value := range r.Recipe.Env {
		if secretmask.NewEnvironmentRedactor([]string{name + "=" + value}).Redact(value) != value {
			value = mask
		}
		env[name] = clean(value)
	}
	r.Recipe.Env = env
	r.Recipe.Steps = slices.Clone(r.Recipe.Steps)
	for i := range r.Recipe.Steps {
		step := &r.Recipe.Steps[i]
		step.Name, step.Run = clean(step.Name), clean(step.Run)
		step.ExpectOutput = clean(step.ExpectOutput)
	}
	r.Steps = slices.Clone(r.Steps)
	for i := range r.Steps {
		step := &r.Steps[i]
		step.Name, step.Command = clean(step.Name), clean(step.Command)
		step.Output = clean(step.Output)
	}
	r.Environment.Details = maps.Clone(r.Environment.Details)
	for name, value := range r.Environment.Details {
		r.Environment.Details[name] = clean(value)
	}
	return r
}
