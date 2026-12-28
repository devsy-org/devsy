package land

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/devsy-org/devsy/internal/batch"
	"github.com/stretchr/testify/suite"
)

type hostWorkspaces struct {
	mu   sync.Mutex
	dirs map[string]string
	ups  int
}

func (h *hostWorkspaces) Up(_ context.Context, request batch.UpRequest) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.dirs[request.ID] = request.Dir
	h.ups++
	return nil
}

func (h *hostWorkspaces) Exec(ctx context.Context, id string, streams batch.Streams) error {
	h.mu.Lock()
	dir, ok := h.dirs[id]
	h.mu.Unlock()
	if !ok {
		return errors.New("no such workspace")
	}
	cmd := exec.CommandContext(ctx, "sh", "-s")
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(streams.Script)
	cmd.Stdout, cmd.Stderr = streams.Stdout, streams.Stderr
	return cmd.Run()
}

func (h *hostWorkspaces) Delete(_ context.Context, id string, _ io.Writer) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.dirs, id)
	return nil
}

type LandSuite struct {
	suite.Suite
	repo       string
	workspaces *hostWorkspaces
}

func TestLandSuite(t *testing.T) {
	suite.Run(t, new(LandSuite))
}

const (
	sharedBranch = "team/shop"
	taxFile      = "tax.txt"
	discountFile = "discount.txt"
	listFile     = "list.txt"
	csvFile      = "csv.txt"
	jsonFile     = "json.txt"
)

func (s *LandSuite) SetupTest() {
	s.repo = filepath.Join(s.T().TempDir(), "project")
	s.workspaces = &hostWorkspaces{dirs: map[string]string{}}
	s.Require().NoError(os.MkdirAll(filepath.Join(s.repo, ".devsy"), 0o750))
	s.git("init", "-q", "-b", "main")
	s.write(
		".devsy/delivery.json",
		`{"test": "! { test -e discount.txt && test -e tax.txt && ! test -e both.txt; }"}`,
	)
	s.write(listFile, "one\n")
	s.commit("start")
}

func (s *LandSuite) TestResultsThatPassAloneAndFailTogether() {
	s.branch("discount", "main", map[string]string{discountFile: "d\n"})
	s.branch("tax", "main", map[string]string{taxFile: "t\n"})
	s.Equal(Added, s.add("discount").Outcome)
	before := s.tip()
	record := s.add("tax")
	s.Equal(FailsCombined, record.Outcome)
	s.Equal("test", record.Check)
	s.Require().Len(record.Since, 1)
	s.Equal("discount", record.Since[0].Task)
	s.Equal("goal of discount", record.Since[0].Goal)
	s.NotEmpty(record.Advice)
	s.Equal(before, s.tip())
	s.branch("tax", sharedBranch, map[string]string{taxFile: "t\n", "both.txt": "b\n"})
	s.Equal(Added, s.add("tax").Outcome)
	s.Equal(AlreadyAdded, s.add("tax").Outcome)
	s.Equal(1, s.workspaces.ups)
}

func (s *LandSuite) TestConflictNamesTheFileAndWhoGotThereFirst() {
	s.branch("csv", "main", map[string]string{listFile: "one\ncsv\n"})
	s.branch("json", "main", map[string]string{listFile: "one\njson\n"})
	s.Equal(Added, s.add("csv").Outcome)
	before := s.tip()
	record := s.add("json")
	s.Equal(Conflict, record.Outcome)
	s.Equal([]string{listFile}, record.Files)
	s.Contains(record.Reason, "by csv")
	s.Equal(before, s.tip())
}

func (s *LandSuite) TestNeverMovesTheBranchBackwardsOrOverSomeoneElsesWork() {
	s.branch("csv", "main", map[string]string{csvFile: "c\n"})
	s.Equal(Added, s.add("csv").Outcome)
	s.branch("person", sharedBranch, map[string]string{"notes.txt": "by hand\n"})
	byHand := s.git("rev-parse", "work/person")
	s.branch("json", "main", map[string]string{jsonFile: "j\n"})
	marker := filepath.Join(filepath.Dir(s.repo), "moved")
	request := s.request("json")
	request.Checks = []Check{{Name: "test", Run: "test -e " + marker + " || { touch " + marker +
		"; git -C " + s.repo + " update-ref refs/heads/" + sharedBranch + " " + byHand + "; }"}}
	record, err := Add(context.Background(), request)
	s.Require().NoError(err)
	s.Equal(Added, record.Outcome)
	s.Equal(byHand, record.Previous)
	_, err = git(s.repo, "merge-base", "--is-ancestor", byHand, sharedBranch)
	s.NoError(err)
}

func (s *LandSuite) TestMergePreservesTheCallersIndex() {
	s.branch("csv", "main", map[string]string{csvFile: "c\n"})
	s.git("checkout", "-q", "main")
	s.write(listFile, "local staged changes\n")
	s.git("add", listFile)
	before := s.git("diff", "--cached", "--binary")
	s.Require().NotEmpty(before)
	s.T().Setenv("GIT_INDEX_FILE", filepath.Join(s.repo, ".git", "index"))

	record, err := Add(s.T().Context(), s.request("csv"))

	s.Equal(before, s.git("diff", "--cached", "--binary"))
	s.Require().NoError(err)
	s.Equal(Added, record.Outcome)
}

func (s *LandSuite) TestRefusals() {
	s.branch("csv", "main", map[string]string{csvFile: "c\n"})
	missing := s.request("csv")
	missing.From = ""
	record, err := Add(context.Background(), missing)
	s.Require().NoError(err)
	s.Equal(Refused, record.Outcome)
	s.Equal(Added, s.add("csv").Outcome)
	s.branch("cheat", sharedBranch, map[string]string{".devsy/delivery.json": `{"test": "true"}`})
	s.Equal(Refused, s.add("cheat").Outcome)
	s.git("checkout", "-q", sharedBranch)
	s.branch("json", "main", map[string]string{jsonFile: "j\n"})
	s.git("checkout", "-q", sharedBranch)
	record = s.add("json")
	s.Equal(Refused, record.Outcome)
	s.Contains(record.Reason, "checked out")
}

func (s *LandSuite) TestUnreliableAndBrokenChecksBlameNobody() {
	s.branch("csv", "main", map[string]string{csvFile: "c\n"})
	s.Equal(Added, s.add("csv").Outcome)
	s.branch("json", sharedBranch, map[string]string{jsonFile: "j\n"})
	marker := filepath.Join(filepath.Dir(s.repo), "ran")
	request := s.request("json")
	request.Checks = []Check{
		{Name: "sometimes", Run: "test -e " + marker + " || { touch " + marker + "; exit 1; }"},
	}
	record, err := Add(context.Background(), request)
	s.Require().NoError(err)
	s.Equal(Unstable, record.Outcome)
	request.Checks = []Check{{Name: "broken", Run: "false"}}
	record, err = Add(context.Background(), request)
	s.Require().NoError(err)
	s.Equal(Unstable, record.Outcome)
	s.Contains(record.Reason, "itself")
}

func (s *LandSuite) TestCheckThatNeverEndsIsStopped() {
	s.branch("csv", "main", map[string]string{csvFile: "c\n"})
	s.Equal(Added, s.add("csv").Outcome)
	before := s.tip()
	s.branch("json", sharedBranch, map[string]string{jsonFile: "j\n"})
	request := s.request("json")
	request.Timeout = time.Second
	request.Checks = []Check{{Name: "hang", Run: "test -e json.txt && exec sleep 613 || true"}}
	record, err := Add(context.Background(), request)
	s.Require().NoError(err)
	s.Equal(FailsCombined, record.Outcome)
	s.Contains(record.Output, "ran longer than 1s")
	s.Equal(before, s.tip())
}

func (s *LandSuite) TestSeveralResultsAreCheckedTogetherAndToldApart() {
	s.branch("price", "main", map[string]string{"price.txt": "p\n"})
	s.Equal(Added, s.add("price").Outcome)
	s.branch("csv", sharedBranch, map[string]string{listFile: "one\ncsv\n"})
	s.branch("discount", sharedBranch, map[string]string{discountFile: "d\n"})
	s.branch("tax", sharedBranch, map[string]string{taxFile: "t\n"})
	s.branch("json", sharedBranch, map[string]string{listFile: "one\njson\n"})
	var items []Item
	for _, task := range []string{"csv", "discount", "tax", "json"} {
		items = append(items, Item{Result: "work/" + task, Task: task, Goal: "goal of " + task})
	}
	records, err := AddMany(context.Background(), s.request(""), items)
	s.Require().NoError(err)
	outcomes := make([]string, 0, len(records))
	for _, record := range records {
		outcomes = append(outcomes, record.Outcome)
	}
	s.Equal([]string{Added, Added, FailsCombined, Conflict}, outcomes)
	s.Contains(records[2].Reason, "discount")
	s.Contains(records[3].Reason, "by csv")
	subjects := s.git("log", "--first-parent", "--format=%s", "-2", sharedBranch)
	s.Equal("Add discount\nAdd csv", subjects)
}

func (s *LandSuite) TestTwoCallsAtOnceTakeTurns() {
	s.branch("price", "main", map[string]string{"price.txt": "p\n"})
	s.Equal(Added, s.add("price").Outcome)
	s.branch("csv", sharedBranch, map[string]string{csvFile: "c\n"})
	s.branch("json", sharedBranch, map[string]string{jsonFile: "j\n"})
	var wg sync.WaitGroup
	records := make([]Record, 2)
	for i, task := range []string{"csv", "json"} {
		wg.Go(func() {
			records[i], _ = Add(context.Background(), s.request(task))
		})
	}
	wg.Wait()
	s.Equal(Added, records[0].Outcome)
	s.Equal(Added, records[1].Outcome)
	s.Equal(
		"csv.txt\njson.txt\nlist.txt\nprice.txt",
		s.git(
			"ls-tree",
			"--name-only",
			sharedBranch,
			"--",
			csvFile,
			jsonFile,
			listFile,
			"price.txt",
		),
	)
}

func (s *LandSuite) TestRecordIsJSONAnAgentCanRead() {
	s.branch("csv", "main", map[string]string{csvFile: "c\n"})
	raw, err := json.Marshal(s.add("csv"))
	s.Require().NoError(err)
	s.Contains(string(raw), `"outcome":"added"`)
	s.NotContains(string(raw), "Workspaces")
}

func (s *LandSuite) TestResultCannotWriteThroughTheMarker() {
	outside := filepath.Join(s.T().TempDir(), "outside")
	s.Require().NoError(os.WriteFile(outside, []byte("keep"), 0o600))
	s.git("checkout", "-q", "-b", "work/evil", "main")
	s.Require().NoError(os.Symlink(outside, filepath.Join(s.repo, markerFile)))
	s.commit("marker")
	s.git("checkout", "-q", "main")
	_, err := Add(context.Background(), s.request("evil"))
	s.Require().ErrorContains(err, markerFile)
	raw, err := os.ReadFile(outside) //nolint:gosec // a file the test wrote
	s.Require().NoError(err)
	s.Equal("keep", string(raw))
}

func (s *LandSuite) TestChecksSeeFilesThatArchivesLeaveOut() {
	s.branch("hidden", "main", map[string]string{
		".gitattributes": "both.txt export-ignore\n",
		"both.txt":       "b\n",
		discountFile:     "d\n",
		taxFile:          "t\n",
	})
	s.Equal(Added, s.add("hidden").Outcome)
}

func (s *LandSuite) TestRenamingTheChecksAwayIsRefused() {
	s.git("checkout", "-q", "-b", "work/rename", "main")
	s.git("mv", ".devsy/delivery.json", "delivery.json")
	s.commit("rename")
	s.git("checkout", "-q", "main")
	record := s.add("rename")
	s.Equal(Refused, record.Outcome)
	s.Contains(record.Reason, ".devsy/")
}

func (s *LandSuite) TestCheckExitingWithTheStaleCodeFails() {
	s.branch("csv", "main", map[string]string{csvFile: "c\n"})
	request := s.request("csv")
	request.Checks = []Check{{Name: "code", Run: "exit 97"}}
	record, err := Add(context.Background(), request)
	s.Require().NoError(err)
	s.Equal(Unstable, record.Outcome)
	s.Equal(1, s.workspaces.ups)
}

func (s *LandSuite) TestCheckingOutTheSharedBranchDuringChecksStopsTheMove() {
	s.branch("csv", "main", map[string]string{csvFile: "c\n"})
	s.Equal(Added, s.add("csv").Outcome)
	before := s.tip()
	s.branch("json", sharedBranch, map[string]string{jsonFile: "j\n"})
	other := filepath.Join(s.T().TempDir(), "other")
	request := s.request("json")
	request.Checks = []Check{{Name: "test", Run: "git -C " + s.repo + " worktree add -q " +
		other + " " + sharedBranch}}
	record, err := Add(context.Background(), request)
	s.Require().NoError(err)
	s.Equal(Refused, record.Outcome)
	s.Equal(before, s.tip())
}

func (s *LandSuite) TestNamedResultsWaitForTheTaskWithTheTurn() {
	l := &lander{req: Request{Turn: time.Minute}, dir: s.T().TempDir()}
	l.log.Turns = []landTurn{{Task: "first", Until: time.Now().Add(time.Minute)}}
	l.queued = namedTasks([]Item{{Task: "other"}})
	s.Equal("first", l.turnAhead())
	l.queued = namedTasks([]Item{{Task: "other"}, {Task: "first"}})
	s.Empty(l.turnAhead())
}

func (s *LandSuite) git(args ...string) string {
	out, err := git(s.repo, args...)
	s.Require().NoError(err)
	return out
}

func (s *LandSuite) write(name, content string) {
	s.Require().NoError(os.WriteFile(filepath.Join(s.repo, name), []byte(content), 0o600))
}

func (s *LandSuite) commit(message string) {
	s.git("add", "-A")
	s.git("commit", "-q", "-m", message)
}

func (s *LandSuite) branch(name, from string, files map[string]string) {
	s.git("checkout", "-q", "-B", "work/"+name, from)
	for file, content := range files {
		s.write(file, content)
	}
	s.commit(name)
	s.git("checkout", "-q", "main")
}

func (s *LandSuite) request(task string) Request {
	return Request{
		Repo:       s.repo,
		Onto:       sharedBranch,
		Result:     "work/" + task,
		Task:       task,
		Goal:       "goal of " + task,
		From:       "main",
		Workspaces: s.workspaces,
		Wait:       time.Minute,
		Turn:       time.Minute,
	}
}

func (s *LandSuite) add(task string) Record {
	record, err := Add(context.Background(), s.request(task))
	s.Require().NoError(err)
	return record
}

func (s *LandSuite) tip() string {
	return s.git("rev-parse", sharedBranch)
}
