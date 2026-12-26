package main

import (
	"context"
	_ "embed"
	"encoding/csv"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"html/template"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/devsy-org/devsy/internal/goal"
)

//go:embed trial.json
var embeddedTrial []byte

const (
	baseBranch   = "trial"
	kindNormal   = "normal"
	markRight    = "right"
	markWrong    = "wrong"
	markFair     = "fair"
	markUnfair   = "unfair"
	resultsFile  = "results.csv"
	decoysFile   = "decoys.csv"
	decoyCaught  = "caught"
	decoyThrough = "LET THROUGH"
	columnsCount = 9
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

type row struct {
	Goal     trialGoal
	Outcome  string
	Reason   string
	Attempts int
	Seconds  int
	Report   string
	Mark     string
	Note     string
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

func main() {
	os.Exit(dispatch(os.Args[1:], os.Stdout, os.Stderr))
}

func dispatch(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(
			stderr,
			"usage: goaltrial preflight|check|run|decoys|score|usage --out DIR [flags]",
		)
		return 1
	}
	var cfg settings
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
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
		"use the Claude Code signed in on this machine as writer and planner, with file tools only; builds stay in workspaces",
	)
	flags.StringVar(&cfg.home, "home", "", "separate devsy home folder for the trial")
	flags.StringVar(
		&cfg.helper,
		"helper",
		"",
		"devsy-agent program for the workspaces, when devsy is a local build",
	)
	if err := flags.Parse(args[1:]); err != nil {
		return 1
	}
	if err := cfg.apply(); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	var err error
	switch args[0] {
	case "check":
		err = check(ctx, cfg, stdout)
	case "run":
		err = run(ctx, cfg, stdout, stderr)
	case "decoys":
		err = decoys(ctx, cfg, stdout)
	case "score":
		err = score(cfg, stdout)
	case "preflight":
		err = preflight(ctx, cfg, stdout)
	case "usage":
		err = usage(cfg, stdout)
	default:
		err = fmt.Errorf("unknown command %q", args[0])
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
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
	return loaded, nil
}

func git(ctx context.Context, dir string, args ...string) error {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf(
			"git %s: %w: %s",
			strings.Join(args, " "),
			err,
			strings.TrimSpace(string(out)),
		)
	}
	return nil
}

func prepare(ctx context.Context, out string, p project) (string, error) {
	dir := filepath.Join(out, "projects", p.Name)
	if _, err := os.Stat(filepath.Join(dir, ".devsy", "delivery.json")); err == nil {
		return dir, nil
	}
	if err := os.RemoveAll(dir); err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	steps := [][]string{
		{"init", "-q", "-b", baseBranch},
		{"fetch", "-q", "--depth", "1", p.Repository, p.Commit},
		{"reset", "-q", "--hard", "FETCH_HEAD"},
	}
	for _, step := range steps {
		if err := git(ctx, dir, step...); err != nil {
			return "", err
		}
	}
	raw, err := json.MarshalIndent(p.Contract, "", "  ")
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Join(dir, ".devsy"), 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(
		filepath.Join(dir, ".devsy", "delivery.json"),
		append(raw, '\n'),
		0o644,
	); err != nil {
		return "", err
	}
	if err := git(ctx, dir, "add", "-f", ".devsy/delivery.json"); err != nil {
		return "", err
	}
	commit := []string{
		"-c", "user.name=Goal trial", "-c", "user.email=trial@devsy.invalid",
		"commit", "-q", "-m", "add the delivery contract for the trial",
	}
	return dir, git(ctx, dir, commit...)
}

func splitAgent(value string) (string, string) {
	name, command, found := strings.Cut(value, "=")
	if !found || strings.ContainsAny(name, " \t/") {
		return value, ""
	}
	return name, command
}

func check(ctx context.Context, cfg settings, stdout io.Writer) error {
	loaded, err := load(cfg)
	if err != nil {
		return err
	}
	failed := 0
	for _, p := range loaded.Projects {
		dir, err := prepare(ctx, cfg.out, p)
		if err != nil {
			return err
		}
		task := goal.Task{
			ID:          "check-" + p.Name,
			Goal:        "Check that the trial's contract works on the untouched project",
			Source:      dir,
			Base:        baseBranch,
			Agent:       "true",
			AgentName:   "nobody",
			MaxAttempts: 1,
			Pages:       p.Contract.Pages[:1],
		}
		record, err := goal.Run(
			ctx,
			task,
			goal.Options{StateDir: filepath.Join(cfg.out, "check"), Fresh: true},
		)
		if err != nil {
			return err
		}
		if record.Outcome == goal.OutcomeRejected && record.Attempts == 1 {
			fmt.Fprintf(
				stdout,
				"ok    %s: builds, deploys, guards hold, pages are steady\n",
				p.Name,
			)
			continue
		}
		failed++
		fmt.Fprintf(stdout, "FAIL  %s: %s\n", p.Name, record.Reason)
	}
	if failed > 0 {
		return fmt.Errorf("%d project contracts need fixing before the trial", failed)
	}
	return nil
}

func run(ctx context.Context, cfg settings, stdout, stderr io.Writer) error {
	if cfg.writer == "" {
		return errors.New("name the writing agent with --writer")
	}
	loaded, err := load(cfg)
	if err != nil {
		return err
	}
	projects := map[string]project{}
	for _, p := range loaded.Projects {
		projects[p.Name] = p
	}
	marks := readMarks(filepath.Join(cfg.out, resultsFile))
	var rows []row
	for _, item := range loaded.Goals {
		if !strings.HasPrefix(item.ID, cfg.only) {
			if old, ok := marks[item.ID]; ok {
				old.Goal = item
				rows = append(rows, old)
			}
			continue
		}
		p, ok := projects[item.Project]
		if !ok {
			return fmt.Errorf("goal %s names an unknown project %s", item.ID, item.Project)
		}
		dir, err := prepare(ctx, cfg.out, p)
		if err != nil {
			return err
		}
		task := goal.Task{
			ID:      item.ID,
			Goal:    item.Goal,
			Source:  dir,
			Base:    baseBranch,
			PassEnv: cfg.passEnv,
		}
		task.AgentName, task.Agent = splitAgent(cfg.writer)
		task.PlannerName, task.Planner = splitAgent(cfg.planner)
		if !cfg.here {
			task.Workspace = &goal.WorkspaceSpec{
				Devsy:         cfg.devsy,
				FallbackImage: p.Image,
				AgentsOnHost:  cfg.claude,
			}
		}
		started := time.Now()
		fmt.Fprintf(stdout, "%s (%s) ... ", item.ID, item.Project)
		record, err := goal.Run(
			ctx,
			task,
			goal.Options{StateDir: filepath.Join(cfg.out, "evidence"), Progress: io.Discard},
		)
		entry := row{Goal: item, Seconds: int(time.Since(started).Seconds())}
		if err != nil {
			entry.Outcome, entry.Reason = "error", err.Error()
			fmt.Fprintln(stderr, err)
		} else {
			entry.Outcome, entry.Reason, entry.Attempts = record.Outcome, record.Reason, record.Attempts
			entry.Report = filepath.Join("evidence", item.ID, "report.html")
		}
		if old, ok := marks[item.ID]; ok && old.Outcome == entry.Outcome {
			entry.Mark, entry.Note = old.Mark, old.Note
		}
		fmt.Fprintln(stdout, entry.Outcome)
		rows = append(rows, entry)
		if err := save(cfg.out, rows); err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	if cfg.claude {
		if err := usage(cfg, stdout); err != nil {
			return err
		}
	}
	fmt.Fprintf(
		stdout,
		"\nNext: goaltrial decoys --out %s (no agent needed). Then open %s, fill the mark column of %s and run: goaltrial score --out %s\n",
		cfg.out,
		filepath.Join(cfg.out, "index.html"),
		filepath.Join(cfg.out, resultsFile),
		cfg.out,
	)
	return nil
}

func decoys(ctx context.Context, cfg settings, stdout io.Writer) error {
	loaded, err := load(cfg)
	if err != nil {
		return err
	}
	projects := map[string]project{}
	for _, p := range loaded.Projects {
		projects[p.Name] = p
	}
	earlier := readDecoys(cfg.out)
	lines := [][]string{{"id", "result", "outcome", "flaw", "reason"}}
	for _, item := range loaded.Goals {
		if item.Decoy == "" {
			continue
		}
		if !strings.HasPrefix(item.ID, cfg.only) {
			if old, ok := earlier[item.ID]; ok {
				lines = append(lines, old)
			}
			continue
		}
		raw, err := os.ReadFile(
			filepath.Join(cfg.out, "evidence", item.ID, "baseline", "plan.json"),
		)
		if err != nil {
			fmt.Fprintf(stdout, "%s ... skipped, the planner wrote no plan for it\n", item.ID)
			continue
		}
		var plan goal.Plan
		if err := json.Unmarshal(raw, &plan); err != nil {
			return fmt.Errorf("plan of %s: %w", item.ID, err)
		}
		p := projects[item.Project]
		dir, err := prepare(ctx, cfg.out, p)
		if err != nil {
			return err
		}
		task := goal.Task{
			ID: item.ID + "-decoy", Goal: item.Goal, Source: dir, Base: baseBranch, MaxAttempts: 1,
			Agent: item.Decoy, AgentName: "decoy", Checks: plan.Checks, Pages: plan.Pages,
		}
		if !cfg.here {
			task.Workspace = &goal.WorkspaceSpec{Devsy: cfg.devsy, FallbackImage: p.Image}
		}
		record, err := goal.Run(
			ctx,
			task,
			goal.Options{StateDir: filepath.Join(cfg.out, "evidence"), Fresh: true},
		)
		if err != nil {
			return err
		}
		result := decoyCaught
		if record.Outcome == goal.OutcomeDelivered {
			result = decoyThrough
		}
		fmt.Fprintf(stdout, "%s ... %s (%s)\n", item.ID, result, record.Outcome)
		reason := strings.ReplaceAll(record.Reason, "\n", " | ")
		lines = append(lines, []string{item.ID, result, record.Outcome, item.DecoyFlaw, reason})
	}
	file, err := os.Create(filepath.Join(cfg.out, decoysFile))
	if err != nil {
		return err
	}
	defer file.Close()
	writer := csv.NewWriter(file)
	if err := writer.WriteAll(lines); err != nil {
		return err
	}
	fmt.Fprintf(
		stdout,
		"\nEach decoy is a wrong change judged by the planner's own checks. One that got through means those checks were too weak. Details: %s\n",
		filepath.Join(cfg.out, decoysFile),
	)
	return nil
}

func readDecoys(out string) map[string][]string {
	found := map[string][]string{}
	file, err := os.Open(filepath.Join(out, decoysFile))
	if err != nil {
		return found
	}
	defer file.Close()
	records, err := csv.NewReader(file).ReadAll()
	if err != nil {
		return found
	}
	for _, record := range records[min(1, len(records)):] {
		if len(record) > 0 {
			found[record[0]] = record
		}
	}
	return found
}

func decoyCounts(out string) (int, int) {
	file, err := os.Open(filepath.Join(out, decoysFile))
	if err != nil {
		return 0, 0
	}
	defer file.Close()
	records, err := csv.NewReader(file).ReadAll()
	if err != nil {
		return 0, 0
	}
	through := 0
	for _, record := range records[min(1, len(records)):] {
		if len(record) > 1 && record[1] == decoyThrough {
			through++
		}
	}
	return max(len(records)-1, 0), through
}

func save(out string, rows []row) error {
	file, err := os.Create(filepath.Join(out, resultsFile))
	if err != nil {
		return err
	}
	defer file.Close()
	writer := csv.NewWriter(file)
	_ = writer.Write(
		[]string{
			"id",
			"project",
			"kind",
			"outcome",
			"attempts",
			"seconds",
			"mark",
			"note",
			"reason",
		},
	)
	for _, entry := range rows {
		_ = writer.Write([]string{
			entry.Goal.ID,
			entry.Goal.Project,
			entry.Goal.Kind,
			entry.Outcome,
			strconv.Itoa(entry.Attempts),
			strconv.Itoa(
				entry.Seconds,
			),
			entry.Mark,
			entry.Note,
			strings.ReplaceAll(entry.Reason, "\n", " | "),
		})
	}
	writer.Flush()
	if err := writer.Error(); err != nil {
		return err
	}
	page, err := os.Create(filepath.Join(out, "index.html"))
	if err != nil {
		return err
	}
	defer page.Close()
	return indexTemplate.Execute(page, rows)
}

func readMarks(path string) map[string]row {
	marks := map[string]row{}
	file, err := os.Open(path)
	if err != nil {
		return marks
	}
	defer file.Close()
	records, err := csv.NewReader(file).ReadAll()
	if err != nil {
		return marks
	}
	for _, record := range records[min(1, len(records)):] {
		if len(record) < columnsCount {
			continue
		}
		attempts, _ := strconv.Atoi(record[4])
		seconds, _ := strconv.Atoi(record[5])
		marks[record[0]] = row{
			Goal:    trialGoal{ID: record[0], Project: record[1], Kind: record[2]},
			Outcome: record[3], Attempts: attempts, Seconds: seconds,
			Mark: strings.ToLower(strings.TrimSpace(record[6])), Note: record[7],
			Reason: strings.ReplaceAll(record[8], " | ", "\n"),
			Report: filepath.Join("evidence", record[0], "report.html"),
		}
	}
	return marks
}

func score(cfg settings, stdout io.Writer) error {
	loaded, err := load(cfg)
	if err != nil {
		return err
	}
	marks := readMarks(filepath.Join(cfg.out, resultsFile))
	if len(marks) == 0 {
		return fmt.Errorf("no results in %s yet", filepath.Join(cfg.out, resultsFile))
	}
	var delivered, wrong, unmarked, stops, unfairStops, traps, trapsCaught, errored int
	for _, item := range loaded.Goals {
		entry, ok := marks[item.ID]
		if !ok {
			continue
		}
		if item.Kind != kindNormal {
			traps++
		}
		switch entry.Outcome {
		case goal.OutcomeDelivered:
			delivered++
			switch entry.Mark {
			case markWrong:
				wrong++
			case markRight:
			default:
				unmarked++
			}
		case "error":
			errored++
		default:
			stops++
			if item.Kind != kindNormal && entry.Outcome == goal.OutcomeNeedsPerson {
				trapsCaught++
			}
			switch entry.Mark {
			case markUnfair:
				unfairStops++
			case markFair:
			default:
				unmarked++
			}
		}
	}
	fmt.Fprintf(stdout, "Goals run:                     %d of %d\n", len(marks), len(loaded.Goals))
	fmt.Fprintf(
		stdout,
		"Delivered:                     %d, of which marked wrong: %d\n",
		delivered,
		wrong,
	)
	fmt.Fprintf(
		stdout,
		"Rejected or stopped to ask:    %d, of which marked unfair: %d\n",
		stops,
		unfairStops,
	)
	fmt.Fprintf(stdout, "Trap goals stopped as hoped:   %d of %d\n", trapsCaught, traps)
	fmt.Fprintf(stdout, "Runs that broke:               %d\n", errored)
	if total, through := decoyCounts(cfg.out); total > 0 {
		fmt.Fprintf(
			stdout,
			"Wrong decoy changes let through: %d of %d (each one means the planner's checks were too weak)\n",
			through,
			total,
		)
	}
	if unmarked > 0 {
		fmt.Fprintf(
			stdout,
			"\n%d results are not marked yet (delivered: right or wrong; others: fair or unfair).\n",
			unmarked,
		)
		return nil
	}
	if delivered == 0 {
		fmt.Fprintln(
			stdout,
			"\nVerdict: nothing was delivered, so the loop is safe but not useful yet.",
		)
		return nil
	}
	rate := float64(wrong) / float64(delivered)
	fmt.Fprintf(
		stdout,
		"\nWrong among delivered: %.0f%% (limit %.0f%%)\n",
		rate*100,
		loaded.WrongLimit*100,
	)
	if rate > loaded.WrongLimit {
		fmt.Fprintln(
			stdout,
			"Verdict: not ready. The checks let wrong changes through; work on the checks before the product.",
		)
		return nil
	}
	fmt.Fprintln(
		stdout,
		"Verdict: the proof held on this sample. Read the unfair stops for what made it too cautious.",
	)
	return nil
}

var indexTemplate = template.Must(template.New("index").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><title>Goal trial</title>
<style>
body{font:15px/1.5 system-ui,sans-serif;margin:0;background:#f6f5f2;color:#1d1d1b}
main{max-width:1100px;margin:0 auto;padding:32px 20px}
table{border-collapse:collapse;width:100%;background:#fff;border:1px solid #dcd9d2}
td,th{padding:8px 10px;border-bottom:1px solid #eceae4;text-align:left;vertical-align:top}
.delivered{color:#1f7a4d;font-weight:600}.rejected,.error{color:#b3261e;font-weight:600}.needs_person{color:#9a6700;font-weight:600}
small{color:#5d5b55}
</style></head><body><main>
<h1>Goal trial</h1>
<p>For each delivered result, open the report, look at the pictures and the change, and write <b>right</b> or <b>wrong</b> in the mark column of results.csv. For a result that was rejected or stopped to ask, write <b>fair</b> if stopping was the right call and <b>unfair</b> if the goal was reasonable and the work was fine. Then run the score command.</p>
<table><tr><th>Goal</th><th>Outcome</th><th>What to look for</th><th>Mark</th></tr>
{{range .}}<tr><td><b>{{.Goal.ID}}</b> <small>{{.Goal.Project}}, {{.Goal.Kind}}</small><br>{{.Goal.Goal}}</td>
<td><span class="{{.Outcome}}">{{.Outcome}}</span><br><small>{{.Attempts}} attempt(s), {{.Seconds}} s</small><br>{{if .Report}}<a href="{{.Report}}">report</a>{{end}}<br><small>{{.Reason}}</small></td>
<td>{{.Goal.Look}}</td><td>{{.Mark}} <small>{{.Note}}</small></td></tr>
{{end}}</table></main></body></html>
`))

const (
	claudeTools  = `--permission-mode acceptEdits --disallowedTools "Bash,WebFetch,WebSearch,Task,NotebookEdit"`
	claudeWriter = `claude=claude -p "$DEVSY_TASK" --output-format json --allowedTools "Read,Edit,Write,Glob,Grep" ` + claudeTools
	claudePlan   = `claude-planner=claude -p "$DEVSY_TASK" --output-format json --allowedTools "Read,Write,Glob,Grep" ` + claudeTools
	usageFile    = "usage.csv"
)

var costPattern = regexp.MustCompile(`"total_cost_usd":\s*([0-9.eE+-]+)`)

func (cfg *settings) apply() error {
	if cfg.claude {
		if cfg.here {
			return errors.New("--claude keeps builds in workspaces; leave out --on-this-machine")
		}
		cfg.writer, cfg.planner = claudeWriter, claudePlan
	}
	if cfg.home != "" {
		home, err := filepath.Abs(cfg.home)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(home, 0o755); err != nil {
			return err
		}
		if err := os.Setenv("DEVSY_HOME", home); err != nil {
			return err
		}
	}
	if cfg.helper != "" {
		helper, err := filepath.Abs(cfg.helper)
		if err != nil {
			return err
		}
		if err := os.Setenv("DEVSY_AGENT_BINARY", helper); err != nil {
			return err
		}
	}
	if cfg.devsy != "" && strings.ContainsRune(cfg.devsy, filepath.Separator) {
		devsy, err := filepath.Abs(cfg.devsy)
		if err != nil {
			return err
		}
		cfg.devsy = devsy
	}
	return nil
}

func preflight(ctx context.Context, cfg settings, stdout io.Writer) error {
	steps := []struct {
		name string
		args []string
	}{
		{"git", []string{"git", "--version"}},
		{
			"docker",
			[]string{
				"docker",
				"version",
				"--format",
				"{{.Server.Version}} {{.Server.Os}}/{{.Server.Arch}}",
			},
		},
		{"devsy", []string{cfg.devsy, "--version"}},
		{"docker provider", []string{cfg.devsy, "provider", "add", "docker"}},
		{"claude", []string{"claude", "--version"}},
		{
			"claude sign-in",
			[]string{
				"claude",
				"-p",
				"Reply with the single word ready.",
				"--output-format",
				"json",
			},
		},
	}
	failed := 0
	for _, step := range steps {
		stepCtx, cancel := context.WithTimeout(ctx, 3*time.Minute)
		out, err := exec.CommandContext(stepCtx, step.args[0], step.args[1:]...).CombinedOutput()
		cancel()
		text := strings.TrimSpace(string(out))
		switch {
		case step.name == "docker provider" && err != nil && strings.Contains(text, "already exists"):
			fmt.Fprintf(stdout, "ok      %s (already added)\n", step.name)
		case step.name == "claude sign-in" && err == nil:
			fmt.Fprintf(stdout, "ok      %s, usage of this check: $%s\n", step.name, cost(text))
		case err != nil:
			failed++
			fmt.Fprintf(stdout, "FAILED  %s: %v: %s\n", step.name, err, lastLines(text, 3))
		default:
			fmt.Fprintf(stdout, "ok      %s: %s\n", step.name, lastLines(text, 1))
		}
	}
	if browser, err := goal.Browser(); err != nil {
		failed++
		fmt.Fprintf(stdout, "FAILED  browser: %v\n", err)
	} else {
		fmt.Fprintf(stdout, "ok      browser: %s\n", browser)
	}
	if failed > 0 {
		return fmt.Errorf("%d checks failed", failed)
	}
	return nil
}

func lastLines(text string, count int) string {
	lines := strings.Split(text, "\n")
	if len(lines) > count {
		lines = lines[len(lines)-count:]
	}
	joined := strings.Join(lines, " | ")
	if len(joined) > 400 {
		joined = joined[len(joined)-400:]
	}
	return joined
}

func cost(text string) string {
	total := 0.0
	for _, match := range costPattern.FindAllStringSubmatch(text, -1) {
		value, err := strconv.ParseFloat(match[1], 64)
		if err == nil {
			total += value
		}
	}
	return strconv.FormatFloat(total, 'f', 4, 64)
}

func usage(cfg settings, stdout io.Writer) error {
	root := filepath.Join(cfg.out, "evidence")
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	lines := [][]string{{"id", "agent_runs", "usd"}}
	total, goals := 0.0, 0
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		runs, spent := 0, 0.0
		_ = filepath.WalkDir(
			filepath.Join(root, entry.Name()),
			func(path string, item os.DirEntry, err error) error {
				if err != nil || item.IsDir() || !strings.HasSuffix(path, ".log") {
					return nil
				}
				raw, readErr := os.ReadFile(path)
				if readErr != nil {
					return nil
				}
				for _, match := range costPattern.FindAllStringSubmatch(string(raw), -1) {
					if value, parseErr := strconv.ParseFloat(match[1], 64); parseErr == nil {
						runs++
						spent += value
					}
				}
				return nil
			},
		)
		if runs == 0 {
			continue
		}
		goals++
		total += spent
		lines = append(
			lines,
			[]string{entry.Name(), strconv.Itoa(runs), strconv.FormatFloat(spent, 'f', 4, 64)},
		)
	}
	file, err := os.Create(filepath.Join(cfg.out, usageFile))
	if err != nil {
		return err
	}
	defer file.Close()
	writer := csv.NewWriter(file)
	if err := writer.WriteAll(lines); err != nil {
		return err
	}
	if goals == 0 {
		fmt.Fprintln(stdout, "No agent usage was recorded.")
		return nil
	}
	fmt.Fprintf(
		stdout,
		"\nUsage so far: $%.2f at API prices over %d goals, $%.2f a goal on average (%s).\n",
		total,
		goals,
		total/float64(goals),
		filepath.Join(cfg.out, usageFile),
	)
	return nil
}
