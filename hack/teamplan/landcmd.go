package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
)

type repeated []string

func (r *repeated) String() string     { return strings.Join(*r, ", ") }
func (r *repeated) Set(v string) error { *r = append(*r, v); return nil }

func cmdLand(args []string) error {
	fs := flag.NewFlagSet("land", flag.ContinueOnError)
	var req LandRequest
	var checks repeated
	fs.StringVar(&req.Repo, "repo", ".", "the repository, or any working folder of it")
	fs.StringVar(&req.Onto, "onto", "", "the shared branch")
	fs.StringVar(&req.Result, "result", "HEAD", "branch or commit to add")
	fs.StringVar(&req.Task, "task", "", "name of the piece of work, shown to others whose results meet it")
	fs.StringVar(&req.Goal, "goal", "", "what the work was for, shown to others whose results meet it")
	fs.StringVar(&req.From, "from", "", "commit to start the shared branch from when it does not exist")
	fs.StringVar(&req.Devsy, "devsy", "", "devsy program; when set, the checks run in a fresh workspace")
	fs.BoolVar(&req.Fresh, "fresh-workspace", false, "with --devsy: build a new workspace for this call and remove it afterwards, instead of keeping one per shared branch")
	fs.BoolVar(&req.Trust, "trust-project", false, "with --devsy: start the workspace with normal host access instead of restricted")
	fs.BoolVar(&req.Remove, "remove-workspace", false, "with --devsy: remove the workspace kept for this shared branch and add nothing")
	fs.BoolVar(&req.AllowContract, "allow-check-changes", false, "accept a result that changes .devsy/")
	fs.DurationVar(&req.Wait, "wait", 10*time.Minute, "how long to wait for another result that is being added")
	fs.DurationVar(&req.Turn, "turn", 10*time.Minute, "how long a named task that was sent back keeps the next turn; 0 turns this off")
	fs.DurationVar(&req.Timeout, "timeout", 10*time.Minute, "how long one check may run")
	fs.Var(&checks, "check", "name=command; repeat for more. Default: the test and checks of .devsy/delivery.json on the shared branch")
	batch := fs.String("batch", "", "file with several results to add in one call, as JSON [{\"result\",\"task\",\"goal\"}]; they are checked together, and apart only when that fails")
	asJSON := fs.Bool("json", false, "print the answer as JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if req.Onto == "" {
		return errors.New("land needs --onto")
	}
	var err error
	if req.Checks, err = parseChecks(checks); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *batch != "" {
		return landBatch(ctx, req, *batch, *asJSON)
	}
	record, err := Land(ctx, req)
	if err != nil {
		return err
	}
	if *asJSON {
		raw, _ := json.MarshalIndent(record, "", "  ")
		fmt.Println(string(raw))
	} else {
		printLand(record)
	}
	if code := landExit(record.Outcome); code != 0 {
		os.Exit(code)
	}
	return nil
}

func landBatch(ctx context.Context, req LandRequest, file string, asJSON bool) error {
	raw, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	var items []LandItem
	if err := json.Unmarshal(raw, &items); err != nil {
		return fmt.Errorf("read %s: %w", file, err)
	}
	records, err := LandMany(ctx, req, items)
	if err != nil {
		return err
	}
	code := 0
	for _, record := range records {
		code = max(code, landExit(record.Outcome))
		if !asJSON {
			fmt.Printf("%s: ", record.Task)
			printLand(record)
		}
	}
	if asJSON {
		out, _ := json.MarshalIndent(records, "", "  ")
		fmt.Println(string(out))
	}
	if code != 0 {
		os.Exit(code)
	}
	return nil
}

func printLand(record LandRecord) {
	switch record.Outcome {
	case landAdded:
		fmt.Printf("Added to %s, which is now %s.\n", record.Onto, short(record.Tip))
	case landAlreadyAdded:
		fmt.Printf("%s already holds this result.\n", record.Onto)
	default:
		fmt.Printf("Not added (%s): %s\n", record.Outcome, record.Reason)
	}
	if record.Output != "" {
		fmt.Println(record.Output)
	}
	for _, landing := range record.Since {
		fmt.Printf("Added since your base: %s (%s) changed %s\n", landing.Task, landing.Goal, strings.Join(landing.Files, ", "))
	}
	if record.Advice != "" {
		fmt.Println(record.Advice)
	}
}

type landInput struct {
	Repo   string   `json:"repo" jsonschema:"path of the git repository, or of any working folder of it"`
	Onto   string   `json:"onto" jsonschema:"the shared branch that results are added to; nobody may have it checked out"`
	Result string   `json:"result" jsonschema:"branch or commit to add"`
	Task   string   `json:"task,omitempty" jsonschema:"short name of this piece of work"`
	Goal   string   `json:"goal,omitempty" jsonschema:"one sentence on what the work was for"`
	From   string   `json:"from,omitempty" jsonschema:"commit to start the shared branch from if it does not exist yet"`
	Checks []string `json:"checks,omitempty" jsonschema:"checks as name=command; leave empty to use the project's own in .devsy/delivery.json"`
}

type landManyInput struct {
	Repo    string     `json:"repo" jsonschema:"path of the git repository, or of any working folder of it"`
	Onto    string     `json:"onto" jsonschema:"the shared branch that results are added to; nobody may have it checked out"`
	Results []LandItem `json:"results" jsonschema:"the pieces of work, each with result (branch or commit), task (short name) and goal (one sentence)"`
	From    string     `json:"from,omitempty" jsonschema:"commit to start the shared branch from if it does not exist yet"`
	Checks  []string   `json:"checks,omitempty" jsonschema:"checks as name=command; leave empty to use the project's own in .devsy/delivery.json"`
}

func cmdMCP(args []string) error {
	fs := flag.NewFlagSet("mcp", flag.ContinueOnError)
	devsy := fs.String("devsy", "", "devsy program; when set, the checks run in a fresh workspace")
	if err := fs.Parse(args); err != nil {
		return err
	}
	server := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "teamplan", Version: "experimental"}, nil)
	sdkmcp.AddTool(server, &sdkmcp.Tool{
		Name: "land_result",
		Description: "Experimental. Hand in one finished piece of work. Devsy puts the result on top of the shared branch " +
			"in a clean checkout and runs the project's checks there. outcome is one of: added (the shared branch now " +
			"holds it; start further work from the branch), already_added, conflict (files lists what collided), " +
			"fails_combined (the checks pass on the branch and fail with this result; check and output say how), " +
			"checks_unstable (the branch fails by itself; nothing is wrong with this result, tell a person), refused. " +
			"For conflict and fails_combined, addedSinceYourBase lists the work that joined after this result was started, " +
			"and advice says what the worker should do before handing in again. Only one result is added at a time; " +
			"a second call waits. A task that was sent back has the next turn for ten minutes: other calls wait for it, " +
			"so give every piece of work its own task name and hand a sent-back result in again promptly.",
	}, func(ctx context.Context, _ *sdkmcp.CallToolRequest, in landInput) (*sdkmcp.CallToolResult, any, error) {
		checks, err := parseChecks(in.Checks)
		if err != nil {
			return nil, nil, err
		}
		record, err := Land(ctx, LandRequest{
			Repo: in.Repo, Onto: in.Onto, Result: in.Result, Task: in.Task, Goal: in.Goal, From: in.From,
			Checks: checks, Devsy: *devsy, Wait: 10 * time.Minute, Turn: 10 * time.Minute,
		})
		if err != nil {
			return nil, nil, err
		}
		raw, _ := json.MarshalIndent(record, "", "  ")
		return &sdkmcp.CallToolResult{Content: []sdkmcp.Content{&sdkmcp.TextContent{Text: string(raw)}}}, record, nil
	})
	sdkmcp.AddTool(server, &sdkmcp.Tool{
		Name: "land_results",
		Description: "Experimental. Hand in several finished pieces of work in one call, for projects whose checks are slow. " +
			"Devsy merges them onto the shared branch in the order given and runs the checks once on all of them. Only if " +
			"that fails does it check them in smaller groups and at last one at a time. results holds one answer per piece " +
			"of work, in the order given, each with the same fields as land_result returns.",
	}, func(ctx context.Context, _ *sdkmcp.CallToolRequest, in landManyInput) (*sdkmcp.CallToolResult, any, error) {
		checks, err := parseChecks(in.Checks)
		if err != nil {
			return nil, nil, err
		}
		records, err := LandMany(ctx, LandRequest{
			Repo: in.Repo, Onto: in.Onto, From: in.From, Checks: checks, Devsy: *devsy, Wait: 10 * time.Minute, Turn: 10 * time.Minute,
		}, in.Results)
		if err != nil {
			return nil, nil, err
		}
		answer := map[string]any{"results": records}
		raw, _ := json.MarshalIndent(answer, "", "  ")
		return &sdkmcp.CallToolResult{Content: []sdkmcp.Content{&sdkmcp.TextContent{Text: string(raw)}}}, answer, nil
	})
	return server.Run(context.Background(), &sdkmcp.StdioTransport{})
}
