package batch

import (
	"fmt"
	"regexp"
	"time"
)

type Status string

const (
	StatusPending     Status = "pending"
	StatusRunning     Status = "running"
	StatusFailed      Status = "failed"
	StatusTestsFailed Status = "tests_failed"
	StatusUnchanged   Status = "unchanged"
	StatusChanged     Status = "changed"
	StatusPublished   Status = "published"
	StatusMerged      Status = "merged"
)

const (
	DefaultParallel = 2
	MaxParallel     = 16
	DefaultTimeout  = time.Hour
	maxScriptBytes  = 1 << 20
	maxPatchBytes   = 20 << 20
	maxRepos        = 200
	minSecretBytes  = 6
)

type Options struct {
	Script          string        `json:"script"`
	TestCommand     string        `json:"testCommand,omitempty"`
	Devcontainer    string        `json:"devcontainer,omitempty"`
	MachineProfile  string        `json:"machineProfile,omitempty"`
	ProviderOptions []string      `json:"providerOptions,omitempty"`
	Secrets         []string      `json:"secrets,omitempty"`
	Env             []string      `json:"env,omitempty"`
	PassEnv         []string      `json:"passEnv,omitempty"`
	Trusted         bool          `json:"trusted,omitempty"`
	Parallel        int           `json:"parallel"`
	Timeout         time.Duration `json:"timeout"`
}

type PullRequest struct {
	Branch string `json:"branch"`
	Head   string `json:"head"`
	URL    string `json:"url,omitempty"`
}

type Repo struct {
	URL         string       `json:"url"`
	Ref         string       `json:"ref,omitempty"`
	TestCommand string       `json:"testCommand,omitempty"`
	Slug        string       `json:"slug"`
	Workspace   string       `json:"workspace"`
	Status      Status       `json:"status"`
	Error       string       `json:"error,omitempty"`
	Warning     string       `json:"warning,omitempty"`
	BaseBranch  string       `json:"baseBranch,omitempty"`
	Base        string       `json:"base,omitempty"`
	Tree        string       `json:"tree,omitempty"`
	Files       int          `json:"files,omitempty"`
	Insertions  int          `json:"insertions,omitempty"`
	Deletions   int          `json:"deletions,omitempty"`
	PullRequest *PullRequest `json:"pullRequest,omitempty"`
}

type Batch struct {
	Name    string    `json:"name"`
	Created time.Time `json:"created"`
	Options Options   `json:"options"`
	Repos   []*Repo   `json:"repos"`
}

var (
	nameRegex    = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)
	envNameRegex = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	objectRegex  = regexp.MustCompile(`^[0-9a-f]{40,64}$`)
)

func ValidateName(name string) error {
	if !nameRegex.MatchString(name) {
		return fmt.Errorf(
			"invalid batch name %q: use up to 40 lowercase letters, digits and dashes", name)
	}
	return nil
}

func New(name string, opts Options, specs []RepoSpec) (*Batch, error) {
	if err := ValidateName(name); err != nil {
		return nil, err
	}
	if err := opts.validate(); err != nil {
		return nil, err
	}
	repos, err := newRepos(name, specs)
	if err != nil {
		return nil, err
	}
	return &Batch{Name: name, Created: time.Now().UTC(), Options: opts, Repos: repos}, nil
}

func (o *Options) validate() error {
	if o.Script == "" {
		return fmt.Errorf("the change script is empty")
	}
	if len(o.Script) > maxScriptBytes {
		return fmt.Errorf("the change script is larger than %d bytes", maxScriptBytes)
	}
	if o.Parallel < 1 || o.Parallel > MaxParallel {
		return fmt.Errorf("parallel must be between 1 and %d", MaxParallel)
	}
	if o.Timeout <= 0 {
		return fmt.Errorf("timeout must be positive")
	}
	for _, name := range o.PassEnv {
		if !envNameRegex.MatchString(name) {
			return fmt.Errorf("invalid environment variable name %q", name)
		}
	}
	return nil
}

func (b *Batch) Failed() int {
	failed := 0
	for _, repo := range b.Repos {
		if repo.Status != StatusChanged && repo.Status != StatusUnchanged &&
			repo.Status != StatusPublished && repo.Status != StatusMerged {
			failed++
		}
	}
	return failed
}

func (r *Repo) needsRun() bool {
	switch r.Status {
	case StatusPending, StatusRunning, StatusFailed, StatusTestsFailed:
		return r.PullRequest == nil
	default:
		return false
	}
}
