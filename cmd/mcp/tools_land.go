package mcp

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/devsy-org/devsy/internal/batch"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/land"
	"github.com/devsy-org/devsy/pkg/config"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
)

const landWait = 10 * time.Minute

type landInput struct {
	Source  string      `json:"source"           jsonschema:"required"`
	Into    string      `json:"into"             jsonschema:"required"`
	Results []land.Item `json:"results"          jsonschema:"required"`
	From    string      `json:"from,omitempty"`
	Checks  []string    `json:"checks,omitempty"`
}

type landOutput struct {
	Results []land.Record `json:"results"`
}

type partialLanding struct {
	ErrorPayload
	Results []land.Record `json:"results"`
}

func (cmd *ServeCmd) landWorkspaces() (batch.Workspaces, error) {
	devsyConfig, err := config.LoadConfig(cmd.Context, cmd.Provider)
	if err != nil {
		return nil, err
	}
	binary, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("find the devsy program: %w", err)
	}
	global := []string{names.FlagValue(names.Context, devsyConfig.DefaultContext)}
	if cmd.Provider != "" {
		global = append(global, names.FlagValue(names.Provider, cmd.Provider))
	}
	return batch.CLIWorkspaces{Binary: binary, Global: global}, nil
}

func (cmd *ServeCmd) land(ctx context.Context, in landInput) (landOutput, error) {
	if in.Source == "" || in.Into == "" || len(in.Results) == 0 {
		return landOutput{}, errors.New("source, into and at least one result are required")
	}
	checks, err := land.ParseChecks(in.Checks)
	if err != nil {
		return landOutput{}, err
	}
	workspaces, err := cmd.landWorkspaces()
	if err != nil {
		return landOutput{}, err
	}
	first := in.Results[0]
	request := land.Request{
		Repo:       in.Source,
		Onto:       in.Into,
		From:       in.From,
		Checks:     checks,
		Wait:       landWait,
		Turn:       landWait,
		Workspaces: workspaces,
		Result:     first.Result,
		Task:       first.Task,
		Goal:       first.Goal,
	}
	records, err := land.AddMany(ctx, request, in.Results)
	return landOutput{Results: records}, err
}

func registerLandTool(s *sdkmcp.Server, cmd *ServeCmd) {
	sdkmcp.AddTool(s, &sdkmcp.Tool{
		Name:        "branch_merge",
		Annotations: changingTool(false),
		Description: "Experimental. Hand in finished work to a shared branch. For each result Devsy " +
			"merges it onto the shared branch in a clean copy, runs the project's checks on that " +
			"copy in a workspace, and moves the branch only if they pass. One result is added at a " +
			"time and a second call waits, so the shared branch always passes its checks. The " +
			"branch only moves forward, and never over work someone else put there.\n" +
			"\n" +
			"source: path of the local git repository or any working folder of it. into: the " +
			"shared branch, which must not be checked out anywhere. results: one or more of " +
			"{result: branch or commit, task: short name, goal: one sentence}; several are checked " +
			"together and apart only if that fails. from: commit to start the shared branch from " +
			"if it does not exist. checks: name=command; leave empty to use the test command and " +
			"checks of .devsy/delivery.json on the shared branch.\n" +
			"\n" +
			"Each answer has outcome: added, already_added, conflict (files lists what collided), " +
			"fails_combined (check and output say what fails once it joins the rest), " +
			"checks_unstable (the branch or the check is at fault, not this result; tell a " +
			"person), or refused. addedSinceYourBase lists the work that joined after the result " +
			"was started, and advice says what its worker should do before handing in again. A " +
			"task that was sent back has the next turn for ten minutes, so give every piece of " +
			"work its own task name and hand a sent-back result in again promptly.",
	}, safeHandler(func(
		ctx context.Context, _ *sdkmcp.CallToolRequest, in landInput,
	) (*sdkmcp.CallToolResult, any, error) {
		out, err := cmd.land(ctx, in)
		if err != nil {
			failed := errorResult(err)
			if len(out.Results) > 0 {
				failed.Content = append(failed.Content, jsonText(out).Content...)
				failed.StructuredContent = partialLanding{
					ErrorPayload: ClassifyError(err),
					Results:      out.Results,
				}
			}
			return failed, nil, nil
		}
		return jsonText(out), out, nil
	}))
}
