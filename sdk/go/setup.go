package devsy

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"
)

type SetupStatusOptions struct {
	Timeout time.Duration
}

type SetupVerdict struct {
	RunID        string   `json:"runId"`
	CommandState string   `json:"commandState"`
	CaptureState string   `json:"captureState"`
	Complete     bool     `json:"complete"`
	Passed       bool     `json:"passed"`
	Failed       []string `json:"failed"`
	Unresolved   []string `json:"unresolved"`
}

func (c *Client) SetupStatus(
	ctx context.Context, name, runID string, opts SetupStatusOptions,
) (*SetupVerdict, error) {
	args, err := setupStatusArgs(name, runID, opts.Timeout)
	if err != nil {
		return nil, err
	}
	out, err := c.run(ctx, invocation{args: args})
	reported, isCLIError := errors.AsType[*Error](err)
	notPassing := isCLIError && reported.ExitCode == 1
	if err != nil && !notPassing {
		return nil, err
	}
	if verdict := readSetupVerdict(out, runID); verdict != nil && verdict.Passed != notPassing {
		return verdict, nil
	}
	if err != nil {
		return nil, err
	}
	return nil, errors.New("devsy: invalid setup verdict for the requested run")
}

func setupStatusArgs(name, runID string, timeout time.Duration) ([]string, error) {
	if err := checkName(name); err != nil {
		return nil, err
	}
	if err := validateSetupRun(runID, timeout); err != nil {
		return nil, err
	}
	args := []string{cmdWorkspace, "setup-status", "--run=" + runID}
	if timeout > 0 {
		args = append(args, "--timeout="+strconv.FormatInt(timeout.Milliseconds(), 10)+"ms")
	}
	return append(args, "--", name), nil
}

func validateSetupRun(runID string, timeout time.Duration) error {
	if id := strings.TrimSpace(runID); id == "" || id == "latest" {
		return errors.New("an exact run ID is required")
	}
	if timeout < 0 || timeout%time.Millisecond != 0 {
		return errors.New("wait timeout must be a nonnegative number of milliseconds")
	}
	return nil
}

func readSetupVerdict(out []byte, runID string) *SetupVerdict {
	var fields map[string]json.RawMessage
	if json.Unmarshal(out, &fields) != nil {
		return nil
	}
	var v SetupVerdict
	var complete, passed *bool
	for name, target := range map[string]any{
		"runId": &v.RunID, "commandState": &v.CommandState, "captureState": &v.CaptureState,
		"complete": &complete, "passed": &passed, "failed": &v.Failed, "unresolved": &v.Unresolved,
	} {
		if json.Unmarshal(fields[name], target) != nil {
			return nil
		}
	}
	if v.RunID != runID || complete == nil || passed == nil {
		return nil
	}
	v.Complete, v.Passed = *complete, *passed
	if !v.valid() {
		return nil
	}
	return &v
}

func (v *SetupVerdict) valid() bool {
	passed := v.Complete && v.CommandState == "succeeded" && len(v.Failed) == 0 &&
		len(v.Unresolved) == 0
	return v.hasFields() && (!v.Complete || v.CaptureState == "complete") && v.Passed == passed
}

func (v *SetupVerdict) hasFields() bool {
	return v.CommandState != "" && v.CaptureState != "" && v.Failed != nil &&
		v.Unresolved != nil && !slices.Contains(v.Failed, "") && !slices.Contains(v.Unresolved, "")
}
