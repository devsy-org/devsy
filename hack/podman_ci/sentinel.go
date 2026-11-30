package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	sentinelExitCode       = 124
	sentinelMachine        = "podman-machine-default"
	sentinelWSL            = "wsl.exe"
	sentinelCommandTimeout = 5 * time.Second
	sentinelStopTimeout    = 4 * time.Second
	sentinelEvidenceBudget = 8 * time.Second
	sentinelMargin         = 15 * time.Second
	lowestUserPID          = 5
	sentinelTitle          = "Windows podman start sentinel"
	sentinelEvidenceDir    = "devsy-ci"
	sentinelEvidenceFile   = "podman-sentinel.log"
	envGitHubActions       = "GITHUB_ACTIONS"
	envRunnerOS            = "RUNNER_OS"
	runnerOSWindows        = "Windows"
)

// procEntry is one process in a snapshot of the host.
type procEntry struct {
	PID  int
	Name string
}

// sentinelHost is the part of the sentinel that touches the operating system.
type sentinelHost interface {
	// WaitForExit reports whether pid exited within timeout. A pid that no
	// longer exists counts as exited.
	WaitForExit(pid int, timeout time.Duration) (bool, error)
	// Descendants returns root first, then every process that reaches root
	// through its parent links, parents before children.
	Descendants(root int) []procEntry
	Kill(pid int) error
}

type sentinelConfig struct {
	ParentPID    int
	SelfPID      int
	Deadline     time.Duration
	EvidencePath string
	SummaryPath  string
	PodmanPath   string
}

type sentinel struct {
	host   sentinelHost
	runner Runner
	files  FileSystem
	log    *Logger
	cfg    sentinelConfig
	now    func() time.Time
}

// sentinelEnabled limits the sentinel to Windows jobs on GitHub Actions, so
// a developer machine never runs it.
func sentinelEnabled(getenv func(string) string) bool {
	return getenv(envGitHubActions) == githubActionsTrue && getenv(envRunnerOS) == runnerOSWindows
}

func sentinelEvidencePath(runnerTemp string) string {
	return filepath.Join(runnerTemp, sentinelEvidenceDir, sentinelEvidenceFile)
}

// run waits for the setup process. It returns 0 when that process exits first
// and sentinelExitCode after it stopped a process that outlived the deadline.
func (s *sentinel) run() int {
	if s.cfg.ParentPID < lowestUserPID {
		s.log.Printf("[podman-sentinel] refusing to watch pid %d", s.cfg.ParentPID)
		return 0
	}
	exited, err := s.host.WaitForExit(s.cfg.ParentPID, s.cfg.Deadline)
	if err != nil {
		s.log.Printf(
			"[podman-sentinel] cannot watch pid %d, standing down: %v",
			s.cfg.ParentPID,
			err,
		)
		return 0
	}
	if exited {
		s.log.Printf("[podman-sentinel] setup exited before the deadline")
		return 0
	}
	s.fire()
	return sentinelExitCode
}

// fire records evidence first and only then stops processes, so the record
// exists even when a stop call blocks.
func (s *sentinel) fire() {
	// The sentinel is a child of the process it watches and must outlive it.
	tree := slices.DeleteFunc(
		s.host.Descendants(s.cfg.ParentPID),
		func(p procEntry) bool { return p.PID == s.cfg.SelfPID },
	)
	s.log.Printf(
		"[podman-sentinel] deadline_exceeded pid=%d deadline_ms=%d tree=%d",
		s.cfg.ParentPID, s.cfg.Deadline.Milliseconds(), len(tree),
	)
	evidence := s.collectEvidence(tree)
	s.saveEvidence(evidence)
	s.killTree(tree)
	s.stopMachine()
}

func (s *sentinel) collectEvidence(tree []procEntry) string {
	var out strings.Builder
	fmt.Fprintf(
		&out,
		"sentinel fired: parent pid %d still running after %s\n",
		s.cfg.ParentPID,
		s.cfg.Deadline,
	)
	out.WriteString("process tree (parents first):\n")
	for _, p := range tree {
		fmt.Fprintf(&out, "  pid=%d name=%s\n", p.PID, p.Name)
	}
	s.runEvidenceCommands(&out)
	return out.String()
}

// runEvidenceCommands runs the probes one after another inside one shared
// budget, so slow probes cannot push the kill past the step timeout.
func (s *sentinel) runEvidenceCommands(out *strings.Builder) {
	clock := s.now
	if clock == nil {
		clock = time.Now
	}
	start := clock()
	for _, c := range s.evidenceCommands() {
		remaining := sentinelEvidenceBudget - clock().Sub(start)
		if remaining <= 0 {
			fmt.Fprintf(
				out,
				"\n$ %s %s\nskipped: evidence budget exhausted\n",
				c.Path,
				strings.Join(c.Args, " "),
			)
			continue
		}
		c.Timeout = min(c.Timeout, remaining)
		result := s.runner.Run(context.Background(), c)
		fmt.Fprintf(
			out,
			"\n$ %s %s\nexit=%s timed_out=%t\n%s\n",
			c.Path,
			strings.Join(c.Args, " "),
			exitCodeString(result.ExitCode),
			result.TimedOut,
			result.Output(),
		)
	}
}

func (s *sentinel) evidenceCommands() []CommandSpec {
	t := sentinelCommandTimeout
	return []CommandSpec{
		{Path: sentinelWSL, Args: []string{"-l", "-v"}, Timeout: t},
		{Path: sentinelWSL, Args: []string{"--status"}, Timeout: t},
		{Path: s.cfg.PodmanPath, Args: []string{"machine", "inspect"}, Timeout: t},
		{
			Path:    "wevtutil.exe",
			Args:    []string{"qe", "System", "/c:30", "/rd:true", "/f:text"},
			Timeout: t,
		},
	}
}

func (s *sentinel) saveEvidence(evidence string) {
	if s.cfg.EvidencePath != "" {
		if err := writeEvidenceFile(s.cfg.EvidencePath, evidence); err != nil {
			s.log.Printf("[podman-sentinel] evidence file unavailable: %v", err)
		}
	}
	s.log.Printf("[podman-sentinel] evidence:\n%s", evidence)
	hangReporter{log: s.log, files: s.files, summaryPath: s.cfg.SummaryPath}.Report(
		sentinelTitle,
		fmt.Sprintf("PODMAN_SENTINEL_DEADLINE pid=%d", s.cfg.ParentPID),
		evidence,
	)
}

func writeEvidenceFile(path, evidence string) (err error) {
	if err = os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
	}()
	if _, err = io.WriteString(f, evidence); err != nil {
		return err
	}
	return f.Sync()
}

// killTree stops the setup process and its descendants, children first.
func (s *sentinel) killTree(tree []procEntry) {
	for _, p := range slices.Backward(tree) {
		err := s.host.Kill(p.PID)
		s.log.Printf("[podman-sentinel] killed pid=%d name=%s err=%v", p.PID, p.Name, err)
	}
}

func (s *sentinel) stopMachine() {
	for _, args := range [][]string{{"--terminate", sentinelMachine}, {"--shutdown"}} {
		result := s.runner.Run(context.Background(), CommandSpec{
			Path: sentinelWSL, Args: args, Timeout: sentinelStopTimeout,
		})
		s.log.Printf(
			"[podman-sentinel] wsl %s exit=%s timed_out=%t",
			strings.Join(args, " "), exitCodeString(result.ExitCode), result.TimedOut,
		)
	}
}
