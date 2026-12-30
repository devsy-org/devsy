package devsy

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"
)

type CompareMatrixOptions struct {
	RequireTree string
	Providers   []string
	TestCommand string
	Parallel    int
	Timeout     time.Duration
}

type CompareMatrixTarget struct {
	Provider string `json:"provider"`
	Ran      bool   `json:"ran"`
	Passed   bool   `json:"passed"`
}

type CompareMatrixResult struct {
	Comparison string                `json:"comparison"`
	Candidate  string                `json:"candidate"`
	Tree       string                `json:"tree"`
	Passed     bool                  `json:"passed"`
	Targets    []CompareMatrixTarget `json:"targets"`
}

func (c *Client) CompareMatrix(
	ctx context.Context, name, candidate string, opts CompareMatrixOptions,
) (*CompareMatrixResult, error) {
	if err := checkNames(name, candidate); err != nil {
		return nil, err
	}
	if !opts.valid() {
		return nil, errors.New("invalid matrix tree, test command, or execution bounds")
	}
	out, err := c.run(ctx, invocation{args: opts.args(name, candidate)})
	result := readMatrix(out, name, candidate, opts)
	if result != nil && result.Passed == (err == nil) && (err == nil || isCheckExit(err)) {
		return result, err
	}
	if err == nil {
		err = errors.New("devsy: invalid comparison matrix result")
	}
	return nil, err
}

func (opts CompareMatrixOptions) valid() bool {
	n := len(opts.Providers)
	return n > 0 && n <= 16 && opts.Parallel >= 0 && opts.Parallel <= 16 &&
		opts.Timeout >= 0 && checkTreeID.MatchString(opts.RequireTree) && strings.TrimSpace(opts.TestCommand) != ""
}

func (opts CompareMatrixOptions) args(name, candidate string) []string {
	args := []string{cmdAgent, cmdCompare, "matrix", name, candidate}
	args = append(args, "--require-tree="+opts.RequireTree, "--test-cmd="+opts.TestCommand)
	for _, provider := range opts.Providers {
		args = append(args, "--target-provider="+provider)
	}
	if opts.Parallel != 0 {
		args = append(args, "--parallel="+strconv.Itoa(opts.Parallel))
	}
	if opts.Timeout != 0 {
		args = append(args, "--timeout="+opts.Timeout.String())
	}
	return args
}

type matrixTarget struct {
	Provider string `json:"provider"`
	Ran      *bool  `json:"ran"`
	Passed   *bool  `json:"passed"`
}

func readMatrix(out []byte, name, id string, opts CompareMatrixOptions) *CompareMatrixResult {
	var reply struct {
		CompareMatrixResult
		Passed  *bool          `json:"passed"`
		Targets []matrixTarget `json:"targets"`
	}
	if json.Unmarshal(out, &reply) != nil || reply.Passed == nil {
		return nil
	}
	if reply.Comparison != name || reply.Candidate != id ||
		reply.Tree != opts.RequireTree || len(reply.Targets) != len(opts.Providers) {
		return nil
	}
	result := &reply.CompareMatrixResult
	result.Passed = *reply.Passed
	if result.Targets = result.decode(reply.Targets, opts.Providers); result.Targets == nil {
		return nil
	}
	return result
}

func (r *CompareMatrixResult) decode(wire []matrixTarget, names []string) []CompareMatrixTarget {
	targets := make([]CompareMatrixTarget, len(wire))
	for i, t := range wire {
		if !t.valid(names[i]) || (r.Passed && !*t.Passed) {
			return nil
		}
		targets[i] = CompareMatrixTarget{Provider: t.Provider, Ran: *t.Ran, Passed: *t.Passed}
	}
	return targets
}

func (t matrixTarget) valid(name string) bool {
	return t.Provider == name && t.Ran != nil && t.Passed != nil && (!*t.Passed || *t.Ran)
}
