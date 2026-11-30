package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

type sentinelHostFake struct {
	exited      bool
	waitErr     error
	tree        []procEntry
	killed      []int
	killCheck   func()
	waitedFor   time.Duration
	waitedPID   int
	descendants int
}

func (h *sentinelHostFake) WaitForExit(pid int, timeout time.Duration) (bool, error) {
	h.waitedPID, h.waitedFor = pid, timeout
	return h.exited, h.waitErr
}

func (h *sentinelHostFake) Descendants(int) []procEntry {
	h.descendants++
	return h.tree
}

func (h *sentinelHostFake) Kill(pid int) error {
	if h.killCheck != nil {
		h.killCheck()
	}
	h.killed = append(h.killed, pid)
	return nil
}

func sentinelOK(output string) CommandResult {
	code := 0
	return CommandResult{ExitCode: &code, Stdout: output}
}

type sentinelRunnerFake struct {
	calls  []string
	result CommandResult
}

func (r *sentinelRunnerFake) Run(_ context.Context, spec CommandSpec) CommandResult {
	r.calls = append(r.calls, spec.Path+" "+strings.Join(spec.Args, " "))
	return r.result
}

type sentinelFixture struct {
	host     *sentinelHostFake
	runner   *sentinelRunnerFake
	summary  *summaryFS
	out      *bytes.Buffer
	evidence string
	watcher  *sentinel
}

func newSentinelFixture(t *testing.T) *sentinelFixture {
	t.Helper()
	f := &sentinelFixture{
		host: &sentinelHostFake{tree: []procEntry{
			{PID: 100, Name: "devsy-ci-podman.exe"},
			{PID: 101, Name: podmanExe},
			{PID: 102, Name: "wsl.exe"},
		}},
		runner:   &sentinelRunnerFake{result: sentinelOK("evidence-output")},
		summary:  &summaryFS{},
		out:      &bytes.Buffer{},
		evidence: filepath.Join(t.TempDir(), "devsy-ci", "podman-sentinel.log"),
	}
	f.watcher = &sentinel{
		host:   f.host,
		runner: f.runner,
		files:  f.summary,
		log:    &Logger{Out: f.out},
		cfg: sentinelConfig{
			ParentPID:    100,
			Deadline:     295 * time.Second,
			EvidencePath: f.evidence,
			SummaryPath:  testSummaryPath,
			PodmanPath:   podmanExe,
		},
	}
	return f
}

func TestSentinelStandsDownWhenSetupExits(t *testing.T) {
	f := newSentinelFixture(t)
	f.host.exited = true

	if code := f.watcher.run(); code != 0 {
		t.Fatalf("run() = %d, want 0", code)
	}
	if f.host.waitedPID != 100 || f.host.waitedFor != 295*time.Second {
		t.Fatalf("watched pid %d for %s", f.host.waitedPID, f.host.waitedFor)
	}
	if len(f.host.killed) != 0 || len(f.runner.calls) != 0 || f.host.descendants != 0 {
		t.Fatalf(
			"sentinel acted after a clean exit: kills=%v calls=%v",
			f.host.killed,
			f.runner.calls,
		)
	}
	if _, err := os.Stat(f.evidence); err == nil {
		t.Fatal("evidence file written after a clean exit")
	}
}

func TestSentinelStandsDownWhenItCannotWatch(t *testing.T) {
	f := newSentinelFixture(t)
	f.host.waitErr = errors.New("access denied")

	if code := f.watcher.run(); code != 0 {
		t.Fatalf("run() = %d, want 0", code)
	}
	if len(f.host.killed) != 0 || len(f.runner.calls) != 0 {
		t.Fatalf(
			"sentinel acted without a verdict: kills=%v calls=%v",
			f.host.killed,
			f.runner.calls,
		)
	}
}

func TestSentinelWritesEvidenceBeforeItKillsAnything(t *testing.T) {
	f := newSentinelFixture(t)
	f.host.killCheck = func() {
		data, err := os.ReadFile(f.evidence)
		if err != nil || !strings.Contains(string(data), "pid=101 name=podman.exe") {
			t.Fatalf("evidence missing at kill time: %v %q", err, data)
		}
	}

	if code := f.watcher.run(); code != sentinelExitCode {
		t.Fatalf("run() = %d, want %d", code, sentinelExitCode)
	}
	if want := []int{102, 101, 100}; !slices.Equal(f.host.killed, want) {
		t.Fatalf("kill order = %v, want children first %v", f.host.killed, want)
	}
	data, _ := os.ReadFile(f.evidence)
	wants := []string{
		"wsl.exe -l -v", "wsl.exe --status", podmanExe + " machine inspect",
		"wevtutil.exe qe System", "evidence-output",
	}
	for _, want := range wants {
		if !strings.Contains(string(data), want) {
			t.Errorf("evidence lacks %q:\n%s", want, data)
		}
	}
	if !strings.Contains(f.summary.appended[testSummaryPath].String(), sentinelTitle) {
		t.Error("step summary lacks the sentinel report")
	}
}

func TestSentinelNeverKillsItself(t *testing.T) {
	f := newSentinelFixture(t)
	f.host.tree = append(f.host.tree, procEntry{PID: 555, Name: "devsy-ci-podman.exe"})
	f.watcher.cfg.SelfPID = 555

	f.watcher.run()

	if slices.Contains(f.host.killed, 555) {
		t.Fatalf("sentinel killed itself: %v", f.host.killed)
	}
	if want := []int{102, 101, 100}; !slices.Equal(f.host.killed, want) {
		t.Fatalf("kill order = %v, want %v", f.host.killed, want)
	}
}

func TestSentinelStopsOnlyTheMachineAfterTheTree(t *testing.T) {
	f := newSentinelFixture(t)
	f.watcher.run()

	tail := f.runner.calls[len(f.runner.calls)-2:]
	want := []string{"wsl.exe --terminate podman-machine-default", "wsl.exe --shutdown"}
	if !slices.Equal(tail, want) {
		t.Fatalf("last commands = %v, want %v", tail, want)
	}
	for _, call := range f.runner.calls {
		if strings.Contains(call, "unregister") || strings.Contains(call, "rm ") {
			t.Fatalf("sentinel ran a destructive command: %s", call)
		}
	}
}

func TestSentinelKillsEvenWhenEvidenceCommandsHang(t *testing.T) {
	f := newSentinelFixture(t)
	f.runner.result = CommandResult{TimedOut: true, Stderr: "PODMAN_COMMAND_TIMEOUT"}

	if code := f.watcher.run(); code != sentinelExitCode {
		t.Fatalf("run() = %d", code)
	}
	if len(f.host.killed) != 3 {
		t.Fatalf("killed %v, want the whole tree", f.host.killed)
	}
	data, _ := os.ReadFile(f.evidence)
	if !strings.Contains(string(data), "timed_out=true") {
		t.Fatalf("evidence does not record the hung command:\n%s", data)
	}
}

func TestSentinelEnabledOnlyOnWindowsActions(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
		want bool
	}{
		{
			"windows actions",
			map[string]string{"GITHUB_ACTIONS": "true", envRunnerOS: "Windows"},
			true,
		},
		{"linux actions", map[string]string{"GITHUB_ACTIONS": "true", envRunnerOS: "Linux"}, false},
		{"windows laptop", map[string]string{envRunnerOS: "Windows"}, false},
		{"plain", map[string]string{}, false},
	}
	for _, c := range cases {
		if got := sentinelEnabled(func(k string) string { return c.env[k] }); got != c.want {
			t.Errorf("%s: sentinelEnabled = %t, want %t", c.name, got, c.want)
		}
	}
}

func TestSentinelArgsFireBeforeTheStepTimeout(t *testing.T) {
	cfg := SetupConfig{
		PodmanPath:            podmanExe,
		BootstrapTimeout:      270 * time.Second,
		GitHubStepSummaryPath: "summary.md",
	}
	args := sentinelArgs(cfg, 42, "runner-temp")

	joined := strings.Join(args, " ")
	for _, want := range []string{"sentinel", "--parent-pid 42", "--deadline 4m55s", "--podman-path podman.exe"} {
		if !strings.Contains(joined, want) {
			t.Errorf("args lack %q: %s", want, joined)
		}
	}
	if !strings.Contains(joined, filepath.Join("runner-temp", "devsy-ci", "podman-sentinel.log")) {
		t.Errorf("evidence path not under the runner temp directory: %s", joined)
	}
	if deadline := cfg.BootstrapTimeout + sentinelMargin; deadline >= 5*time.Minute {
		t.Errorf("deadline %s is not before the 5 minute step timeout", deadline)
	}
}

func TestCollectDescendantsSkipsReusedAndUnknownParents(t *testing.T) {
	base := time.Unix(1000, 0)
	starts := map[int]time.Time{
		100: base,
		101: base.Add(time.Second),
		102: base.Add(2 * time.Second),
		200: base.Add(-time.Hour), // parent id reused: older than its claimed parent
		300: base,                 // unrelated
	}
	snapshot := []snapProc{
		{PID: 100, ParentPID: 4, Name: "root.exe"},
		{PID: 101, ParentPID: 100, Name: "child.exe"},
		{PID: 102, ParentPID: 101, Name: "grandchild.exe"},
		{PID: 200, ParentPID: 100, Name: "reused.exe"},
		{PID: 300, ParentPID: 4, Name: "other.exe"},
		{PID: 400, ParentPID: 101, Name: "unreadable.exe"},
		{PID: 101, ParentPID: 102, Name: "cycle.exe"},
	}
	started := func(pid int) (time.Time, bool) {
		at, ok := starts[pid]
		return at, ok
	}

	got := collectDescendants(100, snapshot, started)

	var pids []int
	for _, p := range got {
		pids = append(pids, p.PID)
	}
	if want := []int{100, 101, 102}; !slices.Equal(pids, want) {
		t.Fatalf("descendants = %v, want %v", pids, want)
	}
}
