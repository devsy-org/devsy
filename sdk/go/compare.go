package devsy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	cmdAgent   = "agent"
	cmdPool    = "pool"
	cmdCompare = "compare"
	cmdStatus  = "status"
	cmdKeep    = "keep"
)

type CompareOptions struct {
	Name               string
	Source             string
	Task               string
	Agents             []string
	Tries              int
	WaitingExit        int
	LoginExit          int
	TestCommand        string
	SetupCommand       string
	PassEnv            []string
	Secrets            []string
	Parallel           int
	Timeout            time.Duration
	IncludeUncommitted bool
	TrustSource        bool
	Provider           string
	CandidateProviders map[string]string
	Log                io.Writer
}

type Comparison struct {
	Name       string            `json:"name"`
	Candidates []Candidate       `json:"candidates"`
	Review     []CandidateReview `json:"review"`
}

type Candidate struct {
	ID         string `json:"id"`
	Agent      string `json:"agent"`
	Provider   string `json:"provider,omitempty"`
	State      string `json:"state"`
	Tests      string `json:"tests"`
	Error      string `json:"error"`
	LastOutput string `json:"lastOutput"`
	Branch     string `json:"branch"`
	Files      int    `json:"files"`
	Insertions int    `json:"insertions"`
	Deletions  int    `json:"deletions"`
	Unsaved    bool   `json:"unsaved"`
}

type CandidateReview struct {
	ID    string       `json:"id"`
	Files []FileChange `json:"files"`
	Watch []string     `json:"watch"`
}

type FileChange struct {
	Path    string `json:"path"`
	Status  string `json:"status"`
	Added   int    `json:"added"`
	Removed int    `json:"removed"`
	Binary  bool   `json:"binary"`
	Only    bool   `json:"only"`
}

func (c *Client) Compare(ctx context.Context, opts CompareOptions) (*Comparison, error) {
	if err := checkName(opts.Name); err != nil {
		return nil, err
	}
	if opts.Source == "" || opts.Task == "" || len(opts.Agents) == 0 {
		return nil, errors.New("a source folder, a task and at least one agent are required")
	}
	flags, err := opts.flags()
	if err != nil {
		return nil, err
	}
	return c.comparison(ctx, invocation{
		provider: opts.Provider,
		args:     append([]string{cmdAgent, cmdCompare, "run", opts.Name}, flags...),
		stderr:   opts.Log,
	})
}

func (opts CompareOptions) flags() ([]string, error) {
	args := []string{"--source=" + opts.Source, "--task=" + opts.Task}
	repeated := []struct {
		flag   string
		values []string
	}{{"--agent=", opts.Agents}, {"--pass-env=", opts.PassEnv}, {"--secret=", opts.Secrets}}
	for _, list := range repeated {
		for _, value := range list.values {
			args = append(args, list.flag+value)
		}
	}
	args = append(args, opts.optionalFlags()...)
	for _, candidate := range slices.Sorted(maps.Keys(opts.CandidateProviders)) {
		provider := opts.CandidateProviders[candidate]
		if strings.TrimSpace(candidate) == "" || strings.TrimSpace(provider) == "" {
			return nil, errors.New(
				"candidate provider mappings require a nonempty selector and provider",
			)
		}
		args = append(args, "--candidate-provider="+candidate+"="+provider)
	}
	return args, nil
}

func (opts CompareOptions) optionalFlags() []string {
	var args []string
	for _, option := range []struct{ flag, value string }{
		{"--tries=", positive(opts.Tries)},
		{"--waiting-exit=", positive(opts.WaitingExit)},
		{"--login-exit=", positive(opts.LoginExit)},
		{"--test-cmd=", opts.TestCommand},
		{"--setup-cmd=", opts.SetupCommand},
		{"--parallel=", positive(opts.Parallel)},
		{"--timeout=", duration(opts.Timeout)},
	} {
		if option.value != "" {
			args = append(args, option.flag+option.value)
		}
	}
	if opts.IncludeUncommitted {
		args = append(args, "--include-uncommitted")
	}
	if opts.TrustSource {
		args = append(args, "--trust-repository")
	}
	return args
}

func positive(value int) string {
	if value <= 0 {
		return ""
	}
	return strconv.Itoa(value)
}

func duration(value time.Duration) string {
	if value <= 0 {
		return ""
	}
	return value.String()
}

func (c *Client) comparison(ctx context.Context, inv invocation) (*Comparison, error) {
	out, runErr := c.run(ctx, inv)
	var result Comparison
	if err := json.NewDecoder(bytes.NewReader(out)).Decode(&result); err != nil ||
		result.Name == "" {
		if runErr != nil {
			return nil, runErr
		}
		return nil, fmt.Errorf("devsy: read the comparison: unexpected output %q", out)
	}
	return &result, runErr
}

func (c *Client) CompareStatus(ctx context.Context, name string) (*Comparison, error) {
	if err := checkName(name); err != nil {
		return nil, err
	}
	return c.comparison(ctx, invocation{args: []string{cmdAgent, cmdCompare, cmdStatus, name}})
}

func (c *Client) CompareAnswer(
	ctx context.Context, name, candidate, answer string,
) (*Comparison, error) {
	if err := checkNames(name, candidate); err != nil {
		return nil, err
	}
	return c.comparison(ctx, invocation{
		args: []string{cmdAgent, cmdCompare, "answer", "--", name, candidate, answer},
	})
}

func (c *Client) CompareDiff(
	ctx context.Context, name, candidate, other string,
) (string, error) {
	names := []string{name, candidate}
	if other != "" {
		names = append(names, other)
	}
	if err := checkNames(names...); err != nil {
		return "", err
	}
	out, err := c.run(
		ctx,
		invocation{args: append([]string{cmdAgent, cmdCompare, "diff"}, names...)},
	)
	return string(out), err
}

func (c *Client) CompareKeep(ctx context.Context, name, candidate, branch string) error {
	if err := checkNames(name, candidate); err != nil {
		return err
	}
	args := []string{cmdAgent, cmdCompare, cmdKeep, name, candidate}
	if branch != "" {
		args = append(args, "--branch="+branch)
	}
	_, err := c.run(ctx, invocation{args: args})
	return err
}

func (c *Client) CompareDelete(ctx context.Context, name string, opts DeleteOptions) error {
	if err := checkName(name); err != nil {
		return err
	}
	args := []string{cmdAgent, cmdCompare, "delete", name}
	if opts.Force {
		args = append(args, "--force")
	}
	_, err := c.run(ctx, invocation{args: args})
	return err
}

func checkNames(names ...string) error {
	for _, name := range names {
		if err := checkName(name); err != nil {
			return err
		}
	}
	return nil
}
