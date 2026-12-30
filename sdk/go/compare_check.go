package devsy

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"strings"
	"time"
)

var (
	checkProviderName = regexp.MustCompile(`^[a-z0-9-]{1,32}$`)
	checkTreeID       = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)
)

type CompareCheckOptions struct {
	Provider    string
	TestCommand string
	Timeout     time.Duration
	Log         io.Writer
}

type CompareCheckResult struct {
	Comparison string `json:"comparison"`
	Candidate  string `json:"candidate"`
	Tree       string `json:"tree"`
	Provider   string `json:"provider"`
	Passed     bool   `json:"passed"`
}

func (c *Client) CompareCheck(
	ctx context.Context, name, candidate string, opts CompareCheckOptions,
) (*CompareCheckResult, error) {
	if err := checkNames(name, candidate); err != nil {
		return nil, err
	}
	if err := opts.validate(); err != nil {
		return nil, err
	}
	args := []string{
		cmdAgent,
		cmdCompare,
		"check",
		name,
		candidate,
		"--test-cmd=" + opts.TestCommand,
	}
	if opts.Timeout > 0 {
		args = append(args, "--timeout="+opts.Timeout.String())
	}
	out, runErr := c.run(ctx, invocation{args: args, provider: opts.Provider, stderr: opts.Log})
	return finishCompareCheck(readCompareCheck(out, name, candidate, opts.Provider), runErr)
}

func finishCompareCheck(result *CompareCheckResult, runErr error) (*CompareCheckResult, error) {
	if runErr != nil {
		if result != nil && !result.Passed && isCheckExit(runErr) {
			return result, runErr
		}
		return nil, runErr
	}
	if result == nil || !result.Passed {
		return nil, errors.New("devsy: invalid result for the requested comparison check")
	}
	return result, nil
}

func (opts CompareCheckOptions) validate() error {
	switch {
	case !checkProviderName.MatchString(opts.Provider):
		return errors.New("a valid provider is required for the comparison check")
	case strings.TrimSpace(opts.TestCommand) == "":
		return errors.New("a test command is required for the comparison check")
	case opts.Timeout < 0:
		return errors.New("check timeout must not be negative")
	default:
		return nil
	}
}

func isCheckExit(err error) bool {
	var reported *Error
	var exit *ExitError
	return errors.As(err, &reported) || errors.As(err, &exit)
}

func readCompareCheck(out []byte, name, candidate, provider string) *CompareCheckResult {
	var reply struct {
		Comparison string `json:"comparison"`
		Candidate  string `json:"candidate"`
		Tree       string `json:"tree"`
		Provider   string `json:"provider"`
		Passed     *bool  `json:"passed"`
	}
	if err := json.Unmarshal(out, &reply); err != nil || reply.Passed == nil {
		return nil
	}
	if reply.Comparison != name || reply.Candidate != candidate || reply.Provider != provider ||
		!checkTreeID.MatchString(reply.Tree) {
		return nil
	}
	return &CompareCheckResult{
		Comparison: reply.Comparison, Candidate: reply.Candidate, Tree: reply.Tree,
		Provider: reply.Provider, Passed: *reply.Passed,
	}
}
