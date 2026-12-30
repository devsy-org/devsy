package goal

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/devsy-org/devsy/internal/atomicfile"
	"github.com/gofrs/flock"
)

const (
	defaultAttempts = 2
	recordFile      = "record.json"
)

var (
	idPattern       = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,62}$`)
	providerPattern = regexp.MustCompile(`^[a-z0-9-]{1,32}$`)
)

func LoadTask(path string) (Task, error) {
	var task Task
	raw, err := os.ReadFile(path) //nolint:gosec // the task file the caller named
	if err != nil {
		return task, err
	}
	if err := json.Unmarshal(raw, &task); err != nil {
		return task, fmt.Errorf("read %s: %w", path, err)
	}
	return task, nil
}

func missingField(task Task) bool {
	return task.Goal == "" || task.Source == "" ||
		(task.Agent == "" && task.AgentName == "")
}

func agentsNeedCommands(task Task) string {
	if w := task.Workspace; w != nil && w.CheckProvider != "" &&
		!providerPattern.MatchString(w.CheckProvider) {
		return "invalid check provider name"
	}
	onHost := task.Workspace == nil || task.Workspace.AgentsOnHost
	switch {
	case !onHost:
		return ""
	case task.Agent == "":
		return "a built-in agent name needs a workspace; give a command to run on this machine"
	case task.Plan == nil && task.PlannerName != "" && task.Planner == "":
		return "a built-in planner name needs a workspace; give a command to run on this machine"
	}
	return ""
}

func reservedID(id string) bool {
	return id == "target" || strings.HasSuffix(id, ".lock") || strings.HasSuffix(id, ".json") ||
		strings.Contains(id, "..") || strings.HasSuffix(id, ".")
}

func reservedName(task Task) string {
	for _, name := range []string{task.AgentName, task.PlannerName, task.ReviewerName} {
		lower := strings.ToLower(name)
		if lower == CheckerHost || lower == "contract" || lower == "person" ||
			strings.ContainsAny(name, " \t") {
			return name
		}
	}
	return ""
}

func nameProblem(task Task) string {
	switch {
	case !idPattern.MatchString(task.ID):
		return "id must be lower-case letters, digits, dots, dashes or underscores"
	case reservedID(task.ID):
		return "id may not be target, hold two dots in a row, or end in a dot, .lock or .json"
	}
	if name := reservedName(task); name != "" {
		return fmt.Sprintf(
			"the agent name %q is taken by Devsy's own checkers or holds a space",
			name,
		)
	}
	return ""
}

func Normalize(task Task) (Task, error) {
	if problem := nameProblem(task); problem != "" {
		return task, errors.New(problem)
	}
	if missingField(task) {
		return task, errors.New("goal, source and agent are required")
	}
	if problem := agentsNeedCommands(task); problem != "" {
		return task, errors.New(problem)
	}
	if problem := limitProblem(task); problem != "" {
		return task, errors.New(problem)
	}
	if task.Deliver == "" {
		task.Deliver = DeliverBranch
	}
	if task.Deliver != DeliverBranch && task.Deliver != DeliverMerge {
		return task, errors.New("deliver must be branch or merge")
	}
	if task.MaxAttempts <= 0 {
		task.MaxAttempts = defaultAttempts
	}
	return task, nil
}

func readRecord(dir string) (*Record, error) {
	path := filepath.Join(dir, recordFile)
	raw, err := os.ReadFile(path) //nolint:gosec // the record in the state folder
	if err != nil {
		return nil, err
	}
	var record Record
	if err := json.Unmarshal(raw, &record); err != nil {
		return nil, err
	}
	return &record, nil
}

func requestOf(task Task) string {
	task.Answer = ""
	raw, err := json.Marshal(task)
	if err != nil {
		return ""
	}
	if task.subpath != "" {
		raw = append(append(raw, 0), task.subpath...)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func (r *Record) unsettled() bool {
	return r.Outcome == OutcomeNeedsPerson || r.Awaiting != ""
}

func (p prepared) reusable(ctx context.Context) bool {
	record := p.previous
	if record == nil || record.Request != requestOf(p.task) {
		return false
	}
	if record.unsettled() {
		return record.Awaiting == awaitingRelease
	}
	alreadyMerged := record.Outcome == OutcomeDelivered && p.task.Deliver == DeliverMerge &&
		record.Commit == p.baseCommit
	return (record.BaseCommit == p.baseCommit || alreadyMerged) && p.branchStillExists(ctx, record)
}

type Options struct {
	StateDir        string
	TargetDir       string
	Fresh           bool
	Progress        io.Writer
	Wrap            func(Target) Target
	SourceWorkspace WorkspaceAccess
	ReleaseApproved bool

	beforeRelease func() error
	pictureCache  string
}

func refuseCheckedOutMerge(ctx context.Context, task Task) error {
	if task.Deliver != DeliverMerge {
		return nil
	}
	worktrees, _ := git(ctx, task.Source, "worktree", "list", "--porcelain")
	if slices.Contains(strings.Split(worktrees, "\n"), "branch "+headsPrefix+task.Base) {
		return errors.New(
			"deliver merge would move the branch that is checked out in " + task.Source +
				" or one of its worktrees; use deliver branch there, or point source at a bare repository",
		)
	}
	return nil
}

func refuseCheckedOutResult(ctx context.Context, task Task) error {
	branch := "goal/" + task.ID
	worktrees, _ := git(ctx, task.Source, "worktree", "list", "--porcelain")
	if !slices.Contains(strings.Split(worktrees, "\n"), "branch "+headsPrefix+branch) {
		return nil
	}
	return errors.New("the result branch " + branch + " is checked out in " + task.Source +
		" or one of its worktrees; check out another branch there first")
}

func claim(stateDir, id string) (func(), error) {
	if err := os.MkdirAll(stateDir, 0o750); err != nil {
		return nil, err
	}
	lock := flock.New(filepath.Join(stateDir, id+".lock"))
	locked, err := lock.TryLock()
	if err != nil {
		return nil, err
	}
	if !locked {
		return nil, fmt.Errorf("task %s is already running here", id)
	}
	return func() { _ = lock.Unlock() }, nil
}

type prepared struct {
	task        Task
	opts        Options
	stateDir    string
	dir         string
	baseCommit  string
	origin      string
	remote      *remoteBase
	trustSource string
	trustErr    error
	previous    *Record
	recovering  bool
	startedAt   time.Time
}

func prepare(task Task, opts Options) (prepared, error) {
	task, err := Normalize(task)
	if err != nil {
		return prepared{}, err
	}
	if opts.Progress == nil {
		opts.Progress = io.Discard
	}
	stateDir, err := filepath.Abs(opts.StateDir)
	if err != nil {
		return prepared{}, err
	}
	if opts.TargetDir == "" {
		opts.TargetDir = filepath.Join(stateDir, "target")
	}
	return prepared{
		task: task, opts: opts, stateDir: stateDir, dir: filepath.Join(stateDir, task.ID),
		startedAt: time.Now().UTC(),
	}, nil
}

func (p *prepared) claimSource(ctx context.Context) error {
	_, err := os.Stat(journalPath(p.stateDir, p.task.ID))
	p.recovering = !p.opts.Fresh && !errors.Is(err, os.ErrNotExist)
	if err := p.loadSource(ctx); err != nil {
		return err
	}
	if p.recovering {
		return nil
	}
	return errors.Join(refuseCheckedOutMerge(ctx, p.task), refuseCheckedOutResult(ctx, p.task))
}

func (p *prepared) startRecord(ctx context.Context) (kept, pending *Record, err error) {
	if !p.recovering {
		p.previous, _ = readRecord(p.dir)
		if !p.opts.Fresh && p.reusable(ctx) {
			return p.reuseRecord()
		}
		if err := os.RemoveAll(p.dir); err != nil {
			return nil, nil, err
		}
	}
	return nil, nil, os.MkdirAll(p.dir, 0o750)
}

func (p prepared) reuseRecord() (kept, pending *Record, err error) {
	verdict, err := verifyRecord(folderEvidence(p.dir), p.previous)
	if err != nil {
		return nil, nil, err
	}
	if !verdict.Matches {
		return nil, nil, fmt.Errorf(
			"cannot reuse goal %s: %s; inspect it with devsy agent verify %q before running again with --fresh",
			p.task.ID,
			verdict.Problems[0],
			p.dir,
		)
	}
	if p.previous.Awaiting == awaitingRelease {
		if p.releaseApproved() {
			return nil, p.previous, nil
		}
		_, _ = fmt.Fprintf(
			p.opts.Progress,
			"%s still waits for --answer %s\n",
			p.task.ID,
			AnswerRelease,
		)
	} else {
		_, _ = fmt.Fprintf(
			p.opts.Progress,
			"returning the saved record for %s on %.10s\n",
			p.task.ID,
			p.baseCommit,
		)
	}
	return p.previous, nil, nil
}

func (p prepared) releaseApproved() bool {
	if p.remote != nil {
		return p.opts.ReleaseApproved
	}
	return p.task.Answer == AnswerRelease
}

func Run(ctx context.Context, task Task, opts Options) (*Record, error) {
	p, err := prepare(task, opts)
	if err != nil {
		return nil, err
	}
	release, err := claim(p.stateDir, p.task.ID)
	if err != nil {
		return nil, err
	}
	defer release()
	defer func() {
		if p.remote != nil {
			p.remote.close()
		}
	}()
	if err := p.claimSource(ctx); err != nil {
		return nil, err
	}
	return p.run(ctx)
}

func (p prepared) run(ctx context.Context) (*Record, error) {
	kept, pending, err := p.startRecord(ctx)
	if kept != nil {
		p.describeBranch(ctx, kept)
	}
	if err != nil || kept != nil {
		return kept, err
	}
	record, err := p.finish(ctx, pending)
	if err != nil {
		return nil, err
	}
	p.describeBranch(ctx, record)
	if err := p.persist(ctx, record); err != nil {
		return nil, err
	}
	return record, nil
}

func (p prepared) persist(ctx context.Context, record *Record) error {
	if err := saveRecord(record, p.dir); err != nil {
		return err
	}
	if err := attachEvidence(context.WithoutCancel(ctx), p.task.Source, p.dir, record); err != nil {
		_, _ = fmt.Fprintf(
			p.opts.Progress,
			"the evidence could not be attached to the repository: %v\n",
			err,
		)
		record.EvidenceRef = ""
		if err := saveRecord(record, p.dir); err != nil {
			return err
		}
	}
	if record.releaseSettled {
		if err := os.Remove(journalPath(p.stateDir, p.task.ID)); !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func (p prepared) finish(ctx context.Context, pending *Record) (*Record, error) {
	if p.recovering {
		if record, err := readRecord(p.dir); err == nil {
			return record, settle(record, p.interruptedRelease(ctx))
		}
	}
	if pending != nil {
		return p.resume(ctx, pending)
	}
	return p.work(ctx)
}

func (p prepared) work(ctx context.Context) (*Record, error) {
	record := &Record{
		ID: p.task.ID, Goal: p.task.Goal, BaseCommit: p.baseCommit, EvidenceDir: p.dir,
		Request:   requestOf(p.task),
		StartedAt: p.startedAt, Gates: []Gate{},
	}
	run := &loop{
		task: p.task, stateDir: p.stateDir, dir: p.dir, work: filepath.Join(p.dir, "work"),
		targetAt: p.opts.TargetDir, record: record, progress: p.opts.Progress,
		wrap: p.opts.Wrap, beforeRelease: p.opts.beforeRelease, workspaces: map[string]string{},
		pictureCache: p.opts.pictureCache, remote: p.remote, origin: p.origin,
		trustSource: p.trustSource, trustErr: p.trustErr, previous: p.previous,
	}
	record.Writer = run.writerName()
	if p.task.Workspace != nil {
		record.CheckProvider = p.task.Workspace.CheckProvider
	}
	if p.opts.Fresh {
		_ = os.Remove(journalPath(p.stateDir, p.task.ID))
	}
	if err := settle(record, p.checkAndRun(ctx, run)); err != nil {
		return nil, err
	}
	withdraw(ctx, p.task, record)
	return record, nil
}

func (p prepared) checkAndRun(ctx context.Context, run *loop) error {
	if p.recovering {
		return p.interruptedRelease(ctx)
	}
	return run.run(ctx)
}

func settle(record *Record, err error) error {
	stopped, isStop := errors.AsType[*stop](err)
	switch {
	case err == nil:
		record.Outcome = OutcomeDelivered
		record.Reason = verdict(record)
	case isStop:
		record.Outcome = stopped.outcome
		record.Reason = stopped.reason
		record.Question = stopped.question
	default:
		return err
	}
	if problem := independence(record); record.Outcome == OutcomeDelivered && problem != "" {
		record.Outcome = OutcomeNeedsPerson
		record.Reason = problem
	}
	record.FinishedAt = time.Now().UTC()
	record.EvidenceRef = "refs/devsy/goals/" + record.ID + "/evidence"
	return nil
}

func withdraw(ctx context.Context, task Task, record *Record) {
	if record.Outcome == OutcomeDelivered || record.Awaiting != "" {
		return
	}
	if record.Branch != "" && task.Deliver == DeliverMerge {
		remove := []string{"update-ref", "-d", "refs/heads/" + record.Branch}
		if record.Commit != "" {
			remove = append(remove, record.Commit)
		}
		_, _ = git(ctx, task.Source, remove...)
		record.Branch, record.Repository, record.MergeCommand = "", "", ""
	}
	record.Commit = ""
}

func saveRecord(record *Record, dir string) error {
	raw, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return err
	}
	if err := writeReport(record, dir); err != nil {
		return err
	}
	return atomicfile.Write(filepath.Join(dir, recordFile), append(raw, '\n'), 0o644)
}

func writeEvidence(path string, content []byte) error {
	//nolint:gosec // evidence is meant to be read by the person and by git
	return os.WriteFile(path, content, 0o644)
}

func verdict(record *Record) string {
	passed := 0
	for _, gate := range record.Gates {
		if gate.Attempt == record.Attempts && gate.Passed {
			passed++
		}
	}
	return fmt.Sprintf(
		"attempt %d passed all %d checks, none of them made by the agent that wrote the change",
		record.Attempts, passed)
}

func independence(record *Record) string {
	for _, gate := range record.Gates {
		if gate.Attempt != record.Attempts {
			continue
		}
		if !gate.Passed {
			return "a check failed on the delivered attempt: " + gate.Name
		}
		if gate.Checker == record.Writer || gate.Checker == "reviewer "+record.Writer {
			return "the check " + gate.Name + " was made by the agent that wrote the change"
		}
	}
	return ""
}

type fileDigest struct {
	sum     string
	missing bool
}

type evidenceHash func(string) (string, error)

func folderEvidence(dir string) evidenceHash {
	return func(path string) (string, error) {
		return hashFile(filepath.Join(dir, path))
	}
}

func evidenceProblems(digest evidenceHash, record *Record) []string {
	problems := []string{}
	observed := make(map[string]fileDigest)
	for _, gate := range record.Gates {
		for _, item := range gate.Evidence {
			file, found := observed[item.Path]
			if !found {
				sum, err := digest(item.Path)
				file = fileDigest{sum: sum, missing: err != nil}
				observed[item.Path] = file
			}
			switch {
			case file.missing:
				problems = append(
					problems,
					fmt.Sprintf("%s: evidence %s is missing", gate.Name, item.Path),
				)
			case file.sum != item.SHA256:
				problems = append(
					problems,
					fmt.Sprintf(
						"%s: evidence %s was changed after the check",
						gate.Name,
						item.Path,
					),
				)
			}
		}
	}
	return problems
}

func Verify(dir string) (Verification, error) {
	record, err := readRecord(dir)
	if err != nil {
		return Verification{}, err
	}
	return verifyRecord(folderEvidence(dir), record)
}

func verifyRecord(digest evidenceHash, record *Record) (Verification, error) {
	if record.ID == "" || record.Outcome == "" {
		return Verification{}, errors.New("evidence record must contain an id and outcome")
	}
	problems := evidenceProblems(digest, record)
	if record.Outcome == OutcomeDelivered {
		problems = appendDeliveryProblems(record, problems)
	}
	return Verification{
		ID: record.ID, Outcome: record.Outcome, Matches: len(problems) == 0, Problems: problems,
		Commit: record.Commit,
	}, nil
}

func appendDeliveryProblems(record *Record, problems []string) []string {
	if problem := independence(record); problem != "" {
		problems = append(problems, problem)
	}
	if record.Commit == "" {
		problems = append(problems, "a delivered record names no commit")
	}
	if !slices.ContainsFunc(record.Gates, func(gate Gate) bool {
		return gate.Attempt == record.Attempts && len(gate.Evidence) > 0
	}) {
		problems = append(
			problems,
			"a delivered record lists no check with evidence for the delivered attempt",
		)
	}
	return problems
}

func attachEvidence(ctx context.Context, source, dir string, record *Record) error {
	gitDir, err := git(ctx, source, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return err
	}
	index, err := os.CreateTemp("", "goal-evidence-index-")
	if err != nil {
		return err
	}
	_ = index.Close()
	_ = os.Remove(index.Name())
	defer func() { _ = os.Remove(index.Name()) }()
	env := []string{"GIT_INDEX_FILE=" + index.Name(), "GIT_DIR=" + gitDir, "GIT_WORK_TREE=" + dir}
	if _, err := gitEnv(ctx, dir, env, "add", "-A", "--force", "."); err != nil {
		return err
	}
	tree, err := gitEnv(ctx, dir, env, "write-tree")
	if err != nil {
		return err
	}
	message := fmt.Sprintf("evidence for goal %s: %s", record.ID, record.Outcome)
	args := []string{
		"-c", "user.name=Devsy goal", "-c", "user.email=goal@devsy.invalid",
		"commit-tree", tree, "-m", message,
	}
	if record.Commit != "" {
		args = append(args, "-p", record.Commit)
	}
	commit, err := git(ctx, source, args...)
	if err != nil {
		return err
	}
	_, err = git(ctx, source, "update-ref", record.EvidenceRef, commit)
	return err
}
