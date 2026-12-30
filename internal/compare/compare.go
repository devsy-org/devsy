package compare

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/devsy-org/devsy/internal/batch"
)

type State string

const (
	StatePending   State = "pending"
	StateRunning   State = "running"
	StateChanged   State = "changed"
	StateUnchanged State = "unchanged"
	StateWaiting   State = "waiting"
	StateNoLogin   State = "no_login"
	StateFailed    State = "failed"
	StateCancelled State = "cancelled"
)

const (
	TestsPassed = "passed"
	TestsFailed = "failed"
)

const (
	DefaultParallel = 3
	MaxParallel     = 16
	MaxCandidates   = 16
	MaxTries        = 8
	DefaultTimeout  = time.Hour
	maxTaskBytes    = 256 << 10
	maxOutputNote   = 160

	workspaceNameLength = 48
	workspaceHashLength = 6
)

type Agent struct {
	Name        string   `json:"name"`
	Command     string   `json:"command"`
	Resume      string   `json:"resume,omitempty"`
	Session     string   `json:"session,omitempty"`
	WaitingExit int      `json:"waitingExit,omitempty"`
	LoginExit   int      `json:"loginExit,omitempty"`
	LoginText   []string `json:"loginText,omitempty"`
}

type Options struct {
	Task               string        `json:"task"`
	Agents             []Agent       `json:"agents"`
	Tries              int           `json:"tries"`
	Source             string        `json:"source"`
	IncludeUncommitted bool          `json:"includeUncommitted,omitempty"`
	SetupCommand       string        `json:"setupCommand,omitempty"`
	TestCommand        string        `json:"testCommand,omitempty"`
	Devcontainer       string        `json:"devcontainer,omitempty"`
	MachineProfile     string        `json:"machineProfile,omitempty"`
	PrebuildRepo       string        `json:"prebuildRepo,omitempty"`
	Provider           string        `json:"provider,omitempty"`
	ProviderOptions    []string      `json:"providerOptions,omitempty"`
	Secrets            []string      `json:"secrets,omitempty"`
	Env                []string      `json:"env,omitempty"`
	PassEnv            []string      `json:"passEnv,omitempty"`
	Trusted            bool          `json:"trusted,omitempty"`
	KeepWorkspaces     bool          `json:"keepWorkspaces,omitempty"`
	Parallel           int           `json:"parallel"`
	Timeout            time.Duration `json:"timeout"`
}

type Candidate struct {
	ID            string  `json:"id"`
	Agent         string  `json:"agent"`
	Try           int     `json:"try"`
	Workspace     string  `json:"workspace"`
	Provider      string  `json:"provider,omitempty"`
	State         State   `json:"state"`
	Step          string  `json:"step,omitempty"`
	Error         string  `json:"error,omitempty"`
	Warning       string  `json:"warning,omitempty"`
	LastOutput    string  `json:"lastOutput,omitempty"`
	ExitCode      int     `json:"exitCode,omitempty"`
	Before        string  `json:"before,omitempty"`
	Tree          string  `json:"tree,omitempty"`
	Files         int     `json:"files,omitempty"`
	Insertions    int     `json:"insertions,omitempty"`
	Deletions     int     `json:"deletions,omitempty"`
	Tests         string  `json:"tests,omitempty"`
	AgentSeconds  float64 `json:"agentSeconds,omitempty"`
	TestSeconds   float64 `json:"testSeconds,omitempty"`
	WorkspaceKept bool    `json:"workspaceKept,omitempty"`
	Branch        string  `json:"branch,omitempty"`
	Unsaved       bool    `json:"unsaved,omitempty"`
	Outcome       State   `json:"outcome,omitempty"`
	OutcomeError  string  `json:"outcomeError,omitempty"`
}

type Comparison struct {
	Name       string       `json:"name"`
	Created    time.Time    `json:"created"`
	Options    Options      `json:"options"`
	Base       string       `json:"base,omitempty"`
	BaseBranch string       `json:"baseBranch,omitempty"`
	Head       string       `json:"head,omitempty"`
	Warning    string       `json:"warning,omitempty"`
	PID        int          `json:"pid,omitempty"`
	Candidates []*Candidate `json:"candidates"`
}

var (
	nameRegex  = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,29}$`)
	agentRegex = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,19}$`)
)

func ValidateName(name string) error {
	if !nameRegex.MatchString(name) {
		return fmt.Errorf(
			"invalid name %q: use up to 30 lowercase letters, digits and dashes", name)
	}
	return nil
}

func New(name string, opts Options) (*Comparison, error) {
	if err := ValidateName(name); err != nil {
		return nil, err
	}
	if err := opts.validate(); err != nil {
		return nil, err
	}
	c := &Comparison{Name: name, Created: time.Now().UTC(), Options: opts}
	seen := map[string]bool{}
	for _, agent := range opts.Agents {
		if seen[agent.Name] {
			return nil, fmt.Errorf(
				"agent %q is listed twice: use --tries for several tries", agent.Name)
		}
		seen[agent.Name] = true
		for try := 1; try <= opts.Tries; try++ {
			id := agent.Name
			if opts.Tries > 1 {
				id += "-" + strconv.Itoa(try)
			}
			c.Candidates = append(c.Candidates, &Candidate{
				ID: id, Agent: agent.Name, Try: try,
				Workspace: workspaceID(name, id), State: StatePending,
			})
		}
	}
	if len(c.Candidates) > MaxCandidates {
		return nil, fmt.Errorf(
			"%d candidates asked for, at most %d", len(c.Candidates), MaxCandidates)
	}
	return c, nil
}

func workspaceID(name, candidate string) string {
	sum := sha256.Sum256([]byte(name + "\x00" + candidate))
	suffix := "-" + hex.EncodeToString(sum[:])[:workspaceHashLength]
	readable := "cmp-" + name + "-" + candidate
	readable = readable[:min(len(readable), workspaceNameLength-len(suffix))]
	return strings.TrimRight(readable, "-") + suffix
}

func shorten(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	for limit > 0 && !utf8.RuneStart(text[limit]) {
		limit--
	}
	return text[:limit]
}

func (o *Options) validate() error {
	checks := []struct {
		bad     bool
		message string
	}{
		{strings.TrimSpace(o.Task) == "", "the task is empty"},
		{len(o.Task) > maxTaskBytes, "the task is larger than 256 KiB"},
		{len(o.Agents) == 0, "no agent given"},
		{o.Tries < 1 || o.Tries > MaxTries, "tries must be between 1 and 8"},
		{o.Parallel < 1 || o.Parallel > MaxParallel, "parallel must be between 1 and 16"},
		{o.Timeout <= 0, "timeout must be positive"},
	}
	for _, check := range checks {
		if check.bad {
			return errors.New(check.message)
		}
	}
	return o.validateNames()
}

func (o *Options) validateNames() error {
	for _, agent := range o.Agents {
		if !agentRegex.MatchString(agent.Name) {
			return fmt.Errorf(
				"invalid agent name %q: use up to 20 lowercase letters, digits and dashes",
				agent.Name,
			)
		}
		if strings.TrimSpace(agent.Command) == "" {
			return fmt.Errorf("agent %q has no command", agent.Name)
		}
	}
	for _, name := range o.PassEnv {
		if !batch.ValidEnvName(name) {
			return fmt.Errorf("invalid environment variable name %q", name)
		}
	}
	return nil
}

func (c *Comparison) Candidate(id string) (*Candidate, error) {
	ids := make([]string, 0, len(c.Candidates))
	for _, candidate := range c.Candidates {
		if candidate.ID == id {
			return candidate, nil
		}
		ids = append(ids, candidate.ID)
	}
	return nil, fmt.Errorf("no candidate %q in %s: candidates are %s",
		id, c.Name, strings.Join(ids, ", "))
}

func (c *Comparison) ProviderFor(candidate *Candidate) string {
	return cmp.Or(candidate.Provider, c.Options.Provider)
}

func (c *Comparison) Unfinished() int {
	count := 0
	for _, candidate := range c.Candidates {
		if candidate.State != StateChanged && candidate.State != StateUnchanged {
			count++
		}
	}
	return count
}

func (c *Comparison) Unkept() int {
	count, unsaved, kept := 0, 0, false
	for _, candidate := range c.Candidates {
		kept = kept || candidate.Branch != ""
		switch {
		case candidate.Unsaved:
			unsaved++
		case candidate.Files > 0:
			count++
		}
	}
	if kept {
		return unsaved
	}
	return count + unsaved
}

func (c *Comparison) SameAs(candidate *Candidate) []string {
	var same []string
	if candidate.Tree == "" || candidate.Files == 0 {
		return nil
	}
	for _, other := range c.Candidates {
		if other != candidate && other.Tree == candidate.Tree {
			same = append(same, other.ID)
		}
	}
	return same
}

func (c *Comparison) agent(name string) Agent {
	for _, agent := range c.Options.Agents {
		if agent.Name == name {
			return agent
		}
	}
	return Agent{Name: name}
}

func (cand *Candidate) needsRun(retryFailed bool) bool {
	if cand.Unsaved {
		return true
	}
	switch cand.State {
	case StatePending, StateRunning, StateCancelled, StateNoLogin:
		return true
	case StateFailed:
		return retryFailed
	default:
		return false
	}
}
